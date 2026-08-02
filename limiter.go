package golimiter

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Sentinel errors for rate limiting.
var (
	// ErrKeyNotFound is returned when a key doesn't exist in the store.
	ErrKeyNotFound = errors.New("golimiter: key not found")

	// ErrRateLimitExceeded is returned when a request is rate-limited.
	ErrRateLimitExceeded = errors.New("golimiter: rate limit exceeded")

	// ErrInvalidConfig is returned when the limiter configuration is invalid.
	ErrInvalidConfig = errors.New("golimiter: invalid configuration")
)

// Limiter is the main rate limiter that combines an algorithm, store, and configuration.
type Limiter struct {
	opts    *Options
	store   Store
	algo    Algorithm
	keyFunc KeyExtractor

	// cleanup
	cleanupTicker *time.Ticker
	cleanupDone   chan struct{}
	cleanupOnce   sync.Once
}

// New creates a new Limiter with the given options.
// If no store is provided, it uses a default in-memory store.
// If no algorithm is provided, it returns an error.
func New(opts ...Option) (*Limiter, error) {
	o := defaultOptions()
	for _, opt := range opts {
		opt(o)
	}

	if o.Algorithm == nil {
		return nil, ErrInvalidConfig
	}

	l := &Limiter{
		opts:        o,
		store:       o.Store,
		algo:        o.Algorithm,
		keyFunc:     o.KeyExtractor,
		cleanupDone: make(chan struct{}),
	}

	// Start cleanup goroutine if interval is set.
	if o.CleanupInterval > 0 {
		l.cleanupTicker = time.NewTicker(o.CleanupInterval)
		go l.cleanupLoop()
	}

	return l, nil
}

// Allow checks if a request should be allowed.
// It extracts the key from context using the configured KeyExtractor,
// then delegates to the algorithm and store.
func (l *Limiter) Allow(ctx context.Context, keyOverride ...string) (*Result, error) {
	key := l.keyFunc(ctx)
	if len(keyOverride) > 0 && keyOverride[0] != "" {
		key = keyOverride[0]
	}

	if key == "" {
		return nil, ErrInvalidConfig
	}

	result, err := l.algo.Allow(ctx, key, l.store)
	if err != nil {
		return nil, err
	}

	// Fire callbacks.
	if !result.Allowed && l.opts.OnRejected != nil {
		l.opts.OnRejected(ctx, key, result)
	} else if result.Allowed && l.opts.OnAllowed != nil {
		l.opts.OnAllowed(ctx, key, result)
	}

	return result, nil
}

// Reset clears the rate limit state for a given key.
func (l *Limiter) Reset(ctx context.Context, key string) error {
	return l.algo.Reset(ctx, key, l.store)
}

// Close stops the cleanup goroutine and closes the store.
func (l *Limiter) Close() error {
	l.cleanupOnce.Do(func() {
		close(l.cleanupDone)
		if l.cleanupTicker != nil {
			l.cleanupTicker.Stop()
		}
	})
	return l.store.Close()
}

// Store returns the underlying store (for testing or advanced usage).
func (l *Limiter) Store() Store {
	return l.store
}

// cleanupLoop periodically removes expired keys from the store.
func (l *Limiter) cleanupLoop() {
	for {
		select {
		case <-l.cleanupTicker.C:
			l.doCleanup()
		case <-l.cleanupDone:
			return
		}
	}
}

// doCleanup performs one cleanup pass.
// For memory store, this removes expired entries.
// For other stores, this is a no-op (they handle expiry internally).
func (l *Limiter) doCleanup() {
	if ms, ok := l.store.(*MemoryStore); ok {
		ms.Cleanup()
	}
}
