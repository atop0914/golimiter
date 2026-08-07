package otel

import (
	"context"
	"errors"
	"testing"

	"github.com/atop0914/golimiter"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// setupTracer installs an in-memory span exporter and returns a Tracer
// wired to it.
func setupTracer(t *testing.T) (*Tracer, *tracetest.InMemoryExporter) {
	t.Helper()
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	origTP := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(origTP)
		exporter.Reset()
	})
	return New(), exporter
}

// attrMap flattens a span's attributes into a map.
func attrMap(span tracetest.SpanStub) map[string]attribute.Value {
	m := make(map[string]attribute.Value, len(span.Attributes))
	for _, kv := range span.Attributes {
		m[string(kv.Key)] = kv.Value
	}
	return m
}

func newTestLimiter(t *testing.T, rate float64, burst int) *golimiter.Limiter {
	t.Helper()
	l, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(rate, burst)),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func TestWrap_EmitsSpanWithAttributes(t *testing.T) {
	tr, exporter := setupTracer(t)
	limiter := newTestLimiter(t, 10, 10)

	wrapped := Wrap(limiter, tr, WithAlgorithm("token_bucket"), WithKeyExtractor(golimiter.StaticKey("span-key")))

	result, err := wrapped.Allow(context.Background())
	if err != nil {
		t.Fatalf("Allow: %v", err)
	}
	if !result.Allowed {
		t.Fatal("Allow: expected allowed")
	}

	spans := exporter.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1", len(spans))
	}
	span := spans[0]

	if span.Name != "golimiter.allow" {
		t.Errorf("span name = %q, want golimiter.allow", span.Name)
	}
	if span.SpanKind != trace.SpanKindInternal {
		t.Errorf("span kind = %v, want internal", span.SpanKind)
	}

	attrs := attrMap(span)
	checks := []struct {
		key   string
		value string
	}{
		{AttrKey, "span-key"},
		{AttrAlgorithm, "token_bucket"},
	}
	for _, c := range checks {
		if got := attrs[c.key].AsString(); got != c.value {
			t.Errorf("attr %s = %q, want %q", c.key, got, c.value)
		}
	}
	if got := attrs[AttrAllowed].AsBool(); !got {
		t.Errorf("attr %s = false, want true", AttrAllowed)
	}
	if got := attrs[AttrLimit].AsInt64(); got != 10 {
		t.Errorf("attr %s = %d, want 10", AttrLimit, got)
	}
	if got := attrs[AttrRemaining].AsInt64(); got != 9 {
		t.Errorf("attr %s = %d, want 9", AttrRemaining, got)
	}
	// allowed request: no retry_after attribute
	if _, ok := attrs[AttrRetryAfter]; ok {
		t.Errorf("attr %s present on allowed request", AttrRetryAfter)
	}
	// status stays Ok: rate limiting is not an error
	if span.Status.Code != codes.Ok {
		t.Errorf("span status = %v, want Ok", span.Status.Code)
	}
}

func TestWrap_BlockedSpanCarriesRetryAfter(t *testing.T) {
	tr, exporter := setupTracer(t)
	limiter := newTestLimiter(t, 1, 1)

	wrapped := Wrap(limiter, tr, WithAlgorithm("token_bucket"))

	ctx := context.Background()
	if _, err := wrapped.Allow(ctx, "u"); err != nil {
		t.Fatalf("Allow #1: %v", err)
	}
	result, err := wrapped.Allow(ctx, "u")
	if err != nil {
		t.Fatalf("Allow #2: %v", err)
	}
	if result.Allowed {
		t.Fatal("Allow #2: expected blocked")
	}

	spans := exporter.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("got %d spans, want 2", len(spans))
	}
	blocked := spans[1]
	attrs := attrMap(blocked)

	if got := attrs[AttrAllowed].AsBool(); got {
		t.Errorf("attr %s = true, want false", AttrAllowed)
	}
	if got := attrs[AttrRetryAfter].AsInt64(); got <= 0 {
		t.Errorf("attr %s = %d, want > 0", AttrRetryAfter, got)
	}
	if got := attrs[AttrRemaining].AsInt64(); got != 0 {
		t.Errorf("attr %s = %d, want 0", AttrRemaining, got)
	}
	// blocked is still Ok: it is an expected outcome, not a failure
	if blocked.Status.Code != codes.Ok {
		t.Errorf("blocked span status = %v, want Ok", blocked.Status.Code)
	}
}

func TestWrap_ErrorMarksSpanFailed(t *testing.T) {
	tr, exporter := setupTracer(t)

	// An algorithm that always fails forces the limiter to error.
	limiter, err := golimiter.New(
		golimiter.WithAlgorithm(failingAlgorithm{}),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	wrapped := Wrap(limiter, tr)

	_, err = wrapped.Allow(context.Background())
	if err == nil {
		t.Fatal("Allow: expected error from failing algorithm")
	}

	spans := exporter.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want 1", len(spans))
	}
	span := spans[0]
	if span.Status.Code != codes.Error {
		t.Errorf("span status = %v, want Error", span.Status.Code)
	}
	if len(span.Events) == 0 {
		t.Error("span has no events (RecordError missing)")
	}
}

// failingAlgorithm implements golimiter.Algorithm and always errors.
type failingAlgorithm struct{}

func (failingAlgorithm) Allow(context.Context, string, golimiter.Store) (*golimiter.Result, error) {
	return nil, errors.New("algorithm failure")
}
func (failingAlgorithm) Reset(context.Context, string, golimiter.Store) error {
	return errors.New("algorithm failure")
}

func TestWrap_KeyOverrideWins(t *testing.T) {
	tr, exporter := setupTracer(t)
	limiter := newTestLimiter(t, 10, 10)
	wrapped := Wrap(limiter, tr, WithAlgorithm("token_bucket"))

	if _, err := wrapped.Allow(context.Background(), "override-key"); err != nil {
		t.Fatalf("Allow: %v", err)
	}

	spans := exporter.GetSpans()
	attrs := attrMap(spans[0])
	if got := attrs[AttrKey].AsString(); got != "override-key" {
		t.Errorf("attr %s = %q, want override-key", AttrKey, got)
	}
}

func TestWrap_Unwrap(t *testing.T) {
	tr, _ := setupTracer(t)
	limiter := newTestLimiter(t, 10, 10)
	wrapped := Wrap(limiter, tr)
	if wrapped.Unwrap() != limiter {
		t.Error("Unwrap did not return the original limiter")
	}
}

func TestCustomName(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	tr := New(WithTracerProvider(tp), WithName("myapp.ratelimit"))
	limiter := newTestLimiter(t, 10, 10)
	wrapped := Wrap(limiter, tr)

	if _, err := wrapped.Allow(context.Background()); err != nil {
		t.Fatalf("Allow: %v", err)
	}
	spans := exporter.GetSpans()
	if len(spans) != 1 || spans[0].Name != "myapp.ratelimit.allow" {
		t.Fatalf("span name = %v, want myapp.ratelimit.allow", spans[0].Name)
	}
}
