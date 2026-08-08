// Package golimiter provides a comprehensive rate limiting library for Go.
// It supports multiple algorithms (Token Bucket, Sliding Window, Leaky Bucket, GCRA),
// multiple storage backends (in-memory, Redis), and HTTP/gRPC middleware adapters.
//
// Core design:
//   - Interface-first: Algorithm, Store, and KeyExtractor are all interfaces
//   - Zero external dependencies in the core package
//   - Composable: algorithms + backends + middleware can be freely combined
//
// Quick start:
//
//	limiter := golimiter.New(
//	    golimiter.WithAlgorithm(golimiter.NewTokenBucket(100, 200)),
//	    golimiter.WithStore(golimiter.NewMemoryStore()),
//	)
//	result, err := limiter.Allow(context.Background(), "user-123")
package golimiter

import (
	"context"
	"time"
)

// Algorithm defines the rate limiting algorithm interface.
// Each algorithm maintains its own internal state and decides
// whether a request should be allowed.
type Algorithm interface {
	// Allow checks if a single request is allowed under the rate limit.
	// It returns the result with remaining quota and reset information.
	// The store parameter provides access to persistent state (if needed).
	Allow(ctx context.Context, key string, store Store) (*Result, error)

	// Reset clears the rate limit state for the given key.
	Reset(ctx context.Context, key string, store Store) error
}

// Store defines the storage backend interface for rate limit state.
// Implementations can be in-memory, Redis, or any other persistent store.
type Store interface {
	// Get retrieves the counter/token state for a key.
	// Returns ErrKeyNotFound if the key doesn't exist.
	Get(ctx context.Context, key string) (*State, error)

	// Set stores the counter/token state for a key with an optional TTL.
	Set(ctx context.Context, key string, state *State, ttl time.Duration) error

	// Delete removes the rate limit state for a key.
	Delete(ctx context.Context, key string) error

	// Increment atomically increments the counter for a key.
	// If the key doesn't exist, it creates it with the given initial value and TTL.
	// Returns the new counter value after increment.
	Increment(ctx context.Context, key string, initial int64, ttl time.Duration) (int64, error)

	// Close cleans up any resources held by the store.
	Close() error
}

// KeyExtractor extracts a rate limit key from a context.
// This allows per-user, per-IP, per-API-key rate limiting.
type KeyExtractor func(ctx context.Context) string

// Configurable marks an algorithm whose parameters can be updated at
// runtime (hot reload) without rebuilding the limiter. All built-in
// algorithms implement this interface.
//
// SetRate and SetBurst take effect atomically for subsequent requests.
// Existing per-key state self-corrects (token buckets refill at the new
// rate, capacities are clamped), so no state reset is required.
type Configurable interface {
	// SetRate updates the sustained rate (requests/tokens per second).
	// Returns ErrInvalidConfig for non-positive rates.
	SetRate(rate float64) error

	// SetBurst updates the burst capacity. For window-based algorithms
	// this is the maximum requests per window.
	// Returns ErrInvalidConfig for bursts < 1.
	SetBurst(burst int) error
}

// RuleAware marks an algorithm that supports per-key rule overrides
// (see RuleRegistry). Built-in algorithms implement this so that keys
// matching a rule use the rule's rate/burst instead of the defaults.
type RuleAware interface {
	// SetRules installs (or replaces, or clears with nil) the rule
	// registry consulted on every Allow call.
	SetRules(rules *RuleRegistry)
}

// Result represents the outcome of a rate limit check.
type Result struct {
	// Allowed indicates whether the request is permitted.
	Allowed bool

	// Limit is the maximum number of requests allowed in the window.
	Limit int64

	// Remaining is the number of requests remaining in the current window.
	Remaining int64

	// Reset is the time when the rate limit window resets.
	Reset time.Time

	// RetryAfter is the duration to wait before retrying (zero if allowed).
	RetryAfter time.Duration
}

// State represents the internal state of a rate limiter for a given key.
type State struct {
	// Count is the current number of requests (for counter-based algorithms).
	Count int64

	// Tokens is the current number of tokens (for token bucket).
	Tokens float64

	// LastRefill is when tokens were last refilled (for token bucket).
	LastRefill time.Time

	// WindowStart is the start of the current rate limit window.
	WindowStart time.Time

	// Metadata stores algorithm-specific additional state.
	Metadata map[string]interface{}
}
