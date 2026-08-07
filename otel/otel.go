// Package otel provides OpenTelemetry tracing for golimiter.
//
// It is an optional extension living in its own nested module so the core
// golimiter package stays free of external dependencies. Import it only
// when you need distributed tracing:
//
//	tracer := otel.New()
//	limiter, _ := golimiter.New(golimiter.WithAlgorithm(golimiter.NewTokenBucket(100, 200)))
//	wrapped := tracer.Wrap(limiter, otel.WithAlgorithm("token_bucket"))
//	result, _ := wrapped.Allow(ctx, "user-123")
//
// Every Allow call emits a span named "golimiter.allow" (configurable via
// WithName) carrying rate limit semantics following the gen_ai-style
// semantic-convention pattern (custom <scope>.* attribute names):
//
//	golimiter.key          string   rate limit key
//	golimiter.algorithm    string   algorithm label
//	golimiter.allowed      bool     whether the request was permitted
//	golimiter.limit        int64    configured limit
//	golimiter.remaining    int64    remaining quota after the check
//	golimiter.retry_after  int64    retry delay in milliseconds (0 if allowed)
//	golimiter.reset        string   RFC3339 reset time of the window
//
// Rate limit rejections are recorded as normal spans (allowed=false) and
// do NOT set an error status: being rate limited is an expected business
// outcome, not a failure. Only limiter errors (e.g. store failures) mark
// the span as errored.
package otel

import (
	"context"
	"time"

	"github.com/atop0914/golimiter"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Semantic convention attribute names (custom golimiter.* namespace).
const (
	AttrKey          = "golimiter.key"
	AttrAlgorithm    = "golimiter.algorithm"
	AttrAllowed      = "golimiter.allowed"
	AttrLimit        = "golimiter.limit"
	AttrRemaining    = "golimiter.remaining"
	AttrRetryAfter   = "golimiter.retry_after"
	AttrReset        = "golimiter.reset"
	AttrCheckLatency = "golimiter.check_latency_ms"
)

// DefaultName is the span name prefix; spans are named "<name>.allow".
const DefaultName = "golimiter"

// Tracer emits OpenTelemetry spans for rate limit checks.
// It is safe for concurrent use.
type Tracer struct {
	tracer trace.Tracer
	name   string
}

// options configures a Tracer.
type options struct {
	tp   trace.TracerProvider
	name string
}

// Option configures a Tracer.
type Option func(*options)

// WithTracerProvider sets the tracer provider used to create the tracer.
// Defaults to the global OpenTelemetry tracer provider.
func WithTracerProvider(tp trace.TracerProvider) Option {
	return func(o *options) { o.tp = tp }
}

// WithName overrides the span name prefix (default "golimiter").
// Spans are named "<name>.allow".
func WithName(name string) Option {
	return func(o *options) { o.name = name }
}

// New creates a Tracer backed by the global (or supplied) tracer provider.
func New(opts ...Option) *Tracer {
	o := options{name: DefaultName}
	for _, opt := range opts {
		opt(&o)
	}
	tp := o.tp
	if tp == nil {
		tp = otel.GetTracerProvider()
	}
	return &Tracer{
		tracer: tp.Tracer("github.com/atop0914/golimiter/otel"),
		name:   o.name,
	}
}

// wrapOptions configures a WrappedLimiter.
type wrapOptions struct {
	algorithm string
	keyFn     golimiter.KeyExtractor
}

// WrapOption configures a WrappedLimiter.
type WrapOption func(*wrapOptions)

// WithAlgorithm sets the algorithm attribute attached to every span.
// Defaults to "unknown".
func WithAlgorithm(algo string) WrapOption {
	return func(o *wrapOptions) { o.algorithm = algo }
}

// WithKeyExtractor sets how the rate limit key is resolved for spans when
// no key override is passed to Allow. Defaults to "unknown" when the key
// cannot be resolved.
func WithKeyExtractor(fn golimiter.KeyExtractor) WrapOption {
	return func(o *wrapOptions) { o.keyFn = fn }
}

// WrappedLimiter wraps a *golimiter.Limiter and emits a span per Allow
// call. It implements the same Allow/Reset/Close surface as the wrapped
// limiter.
type WrappedLimiter struct {
	inner *golimiter.Limiter
	t     *Tracer
	algo  string
	keyFn golimiter.KeyExtractor
}

// Wrap returns a WrappedLimiter that emits a span per Allow call.
func Wrap(limiter *golimiter.Limiter, t *Tracer, opts ...WrapOption) *WrappedLimiter {
	o := wrapOptions{algorithm: "unknown"}
	for _, opt := range opts {
		opt(&o)
	}
	return &WrappedLimiter{
		inner: limiter,
		t:     t,
		algo:  o.algorithm,
		keyFn: o.keyFn,
	}
}

// Allow checks the rate limit inside a span and returns the result.
func (w *WrappedLimiter) Allow(ctx context.Context, keyOverride ...string) (*golimiter.Result, error) {
	ctx, span := w.t.tracer.Start(ctx, w.t.name+".allow", trace.WithSpanKind(trace.SpanKindInternal))
	defer span.End()

	start := time.Now()
	result, err := w.inner.Allow(ctx, keyOverride...)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return result, err
	}

	key := w.resolveKey(ctx, keyOverride)
	setResultAttributes(span, key, w.algo, result, time.Since(start))
	// A completed (allowed or blocked) check is not a failure.
	span.SetStatus(codes.Ok, "")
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

// resolveKey determines the span key attribute: an explicit key override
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

// setResultAttributes writes the rate limit semantics onto the span.
func setResultAttributes(span trace.Span, key, algorithm string, result *golimiter.Result, d time.Duration) {
	attrs := []attribute.KeyValue{
		attribute.String(AttrKey, key),
		attribute.String(AttrAlgorithm, algorithm),
		attribute.Bool(AttrAllowed, result.Allowed),
		attribute.Int64(AttrLimit, result.Limit),
		attribute.Int64(AttrRemaining, result.Remaining),
		attribute.Int64(AttrCheckLatency, d.Milliseconds()),
	}
	if result.RetryAfter > 0 {
		attrs = append(attrs, attribute.Int64(AttrRetryAfter, result.RetryAfter.Milliseconds()))
	}
	if !result.Reset.IsZero() {
		attrs = append(attrs, attribute.String(AttrReset, result.Reset.Format(time.RFC3339)))
	}
	span.SetAttributes(attrs...)
}
