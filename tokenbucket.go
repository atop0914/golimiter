package golimiter

import (
	"context"
	"math"
	"sync"
	"time"
)

// TokenBucket implements the Token Bucket algorithm.
// It allows bursts up to the bucket capacity and refills tokens at a constant rate.
//
// Parameters:
//   - rate: tokens added per second
//   - burst: maximum token capacity (also the burst size)
//
// Example: rate=10, burst=20 means 10 requests/sec sustained, up to 20 in bursts.
type TokenBucket struct {
	mu      sync.Mutex
	rate    float64 // tokens per second
	burst   float64 // max tokens
	buckets map[string]*tokenBucketState
	rules   *RuleRegistry // optional per-key overrides
}

// tokenBucketState holds the per-key state for token bucket.
type tokenBucketState struct {
	tokens     float64
	lastRefill time.Time
}

// NewTokenBucket creates a new Token Bucket algorithm.
//   - rate: number of tokens added per second
//   - burst: maximum number of tokens the bucket can hold
func NewTokenBucket(rate float64, burst int) *TokenBucket {
	return &TokenBucket{
		rate:    rate,
		burst:   float64(burst),
		buckets: make(map[string]*tokenBucketState),
	}
}

// Allow checks if a request is allowed and consumes one token.
func (tb *TokenBucket) Allow(_ context.Context, key string, _ Store) (*Result, error) {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	// Resolve effective limits: per-key rule overrides the defaults.
	rate, burst := tb.rate, tb.burst
	if tb.rules != nil {
		if r, ok := tb.rules.Lookup(key); ok {
			rate, burst = r.Rate, float64(r.Burst)
		}
	}

	now := time.Now()
	state, ok := tb.buckets[key]

	if !ok {
		// First request: fill bucket to burst capacity.
		state = &tokenBucketState{
			tokens:     burst - 1, // consume one token
			lastRefill: now,
		}
		tb.buckets[key] = state
		return &Result{
			Allowed:   true,
			Limit:     int64(burst),
			Remaining: int64(state.tokens),
			Reset:     now.Add(time.Duration(burst/rate) * time.Second),
		}, nil
	}

	// Refill tokens based on elapsed time.
	elapsed := now.Sub(state.lastRefill).Seconds()
	state.tokens = math.Min(burst, state.tokens+elapsed*rate)
	state.lastRefill = now

	if state.tokens >= 1.0 {
		// Allow: consume one token.
		state.tokens -= 1.0
		return &Result{
			Allowed:   true,
			Limit:     int64(burst),
			Remaining: int64(state.tokens),
			Reset:     now.Add(time.Duration((burst-state.tokens)/rate) * time.Second),
		}, nil
	}

	// Deny: calculate retry-after.
	deficit := 1.0 - state.tokens
	retryAfter := time.Duration(deficit/rate*1000) * time.Millisecond
	if retryAfter < time.Millisecond {
		retryAfter = time.Millisecond
	}

	return &Result{
		Allowed:    false,
		Limit:      int64(burst),
		Remaining:  0,
		Reset:      now.Add(retryAfter),
		RetryAfter: retryAfter,
	}, nil
}

// Reset clears the state for a key.
func (tb *TokenBucket) Reset(_ context.Context, key string, _ Store) error {
	tb.mu.Lock()
	defer tb.mu.Unlock()

	delete(tb.buckets, key)
	return nil
}

// Rate returns the configured rate (tokens per second).
func (tb *TokenBucket) Rate() float64 {
	return tb.rate
}

// Burst returns the configured burst capacity.
func (tb *TokenBucket) Burst() int {
	return int(tb.burst)
}

// SetRate updates the refill rate at runtime (hot reload).
// The change takes effect atomically; existing buckets keep their
// tokens and simply refill at the new rate from now on.
func (tb *TokenBucket) SetRate(rate float64) error {
	if rate <= 0 {
		return ErrInvalidConfig
	}
	tb.mu.Lock()
	tb.rate = rate
	tb.mu.Unlock()
	return nil
}

// SetBurst updates the burst capacity at runtime (hot reload).
// Existing buckets are clamped to the new capacity on their next refill.
func (tb *TokenBucket) SetBurst(burst int) error {
	if burst < 1 {
		return ErrInvalidConfig
	}
	tb.mu.Lock()
	tb.burst = float64(burst)
	tb.mu.Unlock()
	return nil
}

// SetRules installs (or clears with nil) the per-key rule registry.
func (tb *TokenBucket) SetRules(rules *RuleRegistry) {
	tb.mu.Lock()
	tb.rules = rules
	tb.mu.Unlock()
}
