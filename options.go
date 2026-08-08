package golimiter

import (
	"context"
	"time"
)

// Options configures a Limiter instance.
type Options struct {
	// Algorithm is the rate limiting algorithm to use.
	Algorithm Algorithm

	// Store is the storage backend for rate limit state.
	// If nil, a default in-memory store is created.
	Store Store

	// KeyExtractor extracts the rate limit key from context.
	// Defaults to using a static "default" key.
	KeyExtractor KeyExtractor

	// CleanupInterval controls how often expired keys are cleaned up.
	// Only applies to stores that support automatic cleanup.
	// Default: 1 minute. Set to 0 to disable.
	CleanupInterval time.Duration

	// OnRejected is called when a request is rate-limited.
	// Useful for logging, metrics, or custom responses.
	OnRejected func(ctx context.Context, key string, result *Result)

	// OnAllowed is called when a request is allowed.
	OnAllowed func(ctx context.Context, key string, result *Result)

	// RuleRegistry holds per-key rate limit override rules
	// (e.g. VIP users get a higher quota). Rules are consulted on every
	// Allow call and take precedence over the default rate/burst.
	// Only algorithms implementing RuleAware support rules.
	RuleRegistry *RuleRegistry
}

// Option is a function that configures Options.
type Option func(*Options)

// WithAlgorithm sets the rate limiting algorithm.
func WithAlgorithm(algo Algorithm) Option {
	return func(o *Options) {
		o.Algorithm = algo
	}
}

// WithStore sets the storage backend.
func WithStore(store Store) Option {
	return func(o *Options) {
		o.Store = store
	}
}

// WithKeyExtractor sets the key extraction function.
func WithKeyExtractor(ke KeyExtractor) Option {
	return func(o *Options) {
		o.KeyExtractor = ke
	}
}

// WithCleanupInterval sets the cleanup interval for expired keys.
func WithCleanupInterval(d time.Duration) Option {
	return func(o *Options) {
		o.CleanupInterval = d
	}
}

// WithOnRejected sets a callback for rejected requests.
func WithOnRejected(fn func(ctx context.Context, key string, result *Result)) Option {
	return func(o *Options) {
		o.OnRejected = fn
	}
}

// WithOnAllowed sets a callback for allowed requests.
func WithOnAllowed(fn func(ctx context.Context, key string, result *Result)) Option {
	return func(o *Options) {
		o.OnAllowed = fn
	}
}

// WithRuleRegistry installs a per-key rule registry on the limiter.
// Rules grant matching keys their own rate/burst (e.g. VIP users a
// higher quota) and take precedence over the default limits.
// Requires an algorithm that implements RuleAware (all built-ins do).
func WithRuleRegistry(rules *RuleRegistry) Option {
	return func(o *Options) {
		o.RuleRegistry = rules
	}
}

// defaultOptions returns Options with sensible defaults.
func defaultOptions() *Options {
	return &Options{
		Store:           NewMemoryStore(),
		KeyExtractor:    StaticKey("default"),
		CleanupInterval: time.Minute,
	}
}

// StaticKey returns a KeyExtractor that always returns the same key.
func StaticKey(key string) KeyExtractor {
	return func(_ context.Context) string {
		return key
	}
}

// HeaderKey returns a KeyExtractor that extracts the key from an HTTP header.
// This is a convenience for HTTP middleware; the actual header reading
// is done by the middleware adapter.
func HeaderKey(header string) KeyExtractor {
	return func(ctx context.Context) string {
		if v, ok := ctx.Value(contextKey(header)).(string); ok {
			return v
		}
		return ""
	}
}

// contextKey is a private type for context keys to avoid collisions.
type contextKey string
