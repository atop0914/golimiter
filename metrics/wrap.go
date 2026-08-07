package metrics

import (
	"context"
	"time"

	"github.com/atop0914/golimiter"
)

// WrappedLimiter wraps a *golimiter.Limiter and records Prometheus metrics
// for every Allow call. It implements the same Allow/Reset/Close surface as
// the wrapped limiter, so it can be used as a drop-in replacement in code
// that only calls those methods.
type WrappedLimiter struct {
	inner *golimiter.Limiter
	m     *Metrics
	algo  string
	keyFn golimiter.KeyExtractor
}

// wrapOptions configures a WrappedLimiter and the HTTP/gRPC integration
// helpers.
type wrapOptions struct {
	algorithm string
	keyFn     golimiter.KeyExtractor
}

// WrapOption configures a WrappedLimiter or an HTTP/gRPC integration
// helper.
type WrapOption func(*wrapOptions)

// WithAlgorithm sets the algorithm label attached to every recorded metric.
// Defaults to "unknown".
func WithAlgorithm(algo string) WrapOption {
	return func(o *wrapOptions) { o.algorithm = algo }
}

// WithKeyExtractor sets how the rate limit key is resolved for metrics when
// no key override is passed to Allow. Defaults to reading the key from the
// context via golimiter.HeaderKey conventions; when that fails, "unknown"
// is used.
func WithKeyExtractor(fn golimiter.KeyExtractor) WrapOption {
	return func(o *wrapOptions) { o.keyFn = fn }
}

// Wrap returns a WrappedLimiter that records metrics for every Allow call.
//
// Pass the same key extractor the limiter was configured with (via
// golimiter.WithKeyExtractor) so the recorded key label matches the actual
// rate limit key:
//
//	limiter, _ := golimiter.New(
//	    golimiter.WithAlgorithm(golimiter.NewTokenBucket(100, 200)),
//	    golimiter.WithKeyExtractor(golimiter.HeaderKey("X-API-Key")),
//	)
//	wrapped := metrics.Wrap(limiter, m,
//	    metrics.WithAlgorithm("token_bucket"),
//	    metrics.WithKeyExtractor(golimiter.HeaderKey("X-API-Key")),
//	)
func Wrap(limiter *golimiter.Limiter, m *Metrics, opts ...WrapOption) *WrappedLimiter {
	o := wrapOptions{algorithm: "unknown"}
	for _, opt := range opts {
		opt(&o)
	}
	return &WrappedLimiter{
		inner: limiter,
		m:     m,
		algo:  o.algorithm,
		keyFn: o.keyFn,
	}
}

// Allow checks the rate limit and records the outcome as metrics.
func (w *WrappedLimiter) Allow(ctx context.Context, keyOverride ...string) (*golimiter.Result, error) {
	start := time.Now()
	result, err := w.inner.Allow(ctx, keyOverride...)
	if err != nil {
		return result, err
	}

	key := w.resolveKey(ctx, keyOverride)
	w.m.Record(ctx, key, w.algo, result)
	w.m.ObserveDuration(key, w.algo, result.Allowed, time.Since(start))
	return result, nil
}

// Reset delegates to the wrapped limiter.
func (w *WrappedLimiter) Reset(ctx context.Context, key string) error {
	return w.inner.Reset(ctx, key)
}

// Close delegates to the wrapped limiter.
func (w *WrappedLimiter) Close() error {
	return w.inner.Close()
}

// Unwrap returns the underlying *golimiter.Limiter, e.g. to pass it to a
// middleware adapter.
func (w *WrappedLimiter) Unwrap() *golimiter.Limiter {
	return w.inner
}

// resolveKey determines the metric key label: an explicit key override
// wins, then the configured extractor, then "unknown".
func (w *WrappedLimiter) resolveKey(ctx context.Context, keyOverride []string) string {
	if len(keyOverride) > 0 && keyOverride[0] != "" {
		return keyOverride[0]
	}
	if w.keyFn != nil {
		if key := w.keyFn(ctx); key != "" {
			return key
		}
	}
	return "unknown"
}
