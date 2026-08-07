package otel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/atop0914/golimiter"
	grpcmw "github.com/atop0914/golimiter/middleware/grpc"
	httpmw "github.com/atop0914/golimiter/middleware/http"
	"go.opentelemetry.io/otel/codes"
	"google.golang.org/grpc"
)

func TestHTTPMiddlewareOption_EmitsSpan(t *testing.T) {
	tr, exporter := setupTracer(t)
	limiter, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(2, 2)),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = limiter.Close() })

	mw := httpmw.New(limiter, httpmw.WithIPKey(), tr.HTTPMiddlewareOption("token_bucket"))
	handler := mw.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	do := func() int {
		req := httptest.NewRequest("GET", "http://example.com/", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr.Code
	}

	if code := do(); code != http.StatusOK {
		t.Fatalf("request 1 status = %d", code)
	}
	if code := do(); code != http.StatusOK {
		t.Fatalf("request 2 status = %d", code)
	}
	if code := do(); code != http.StatusTooManyRequests {
		t.Fatalf("request 3 status = %d", code)
	}

	spans := exporter.GetSpans()
	if len(spans) != 3 {
		t.Fatalf("got %d spans, want 3", len(spans))
	}

	// First span: allowed request.
	first := spans[0]
	if first.Name != "golimiter.http" {
		t.Errorf("span name = %q, want golimiter.http", first.Name)
	}
	if first.SpanKind != 2 { // SpanKindServer
		t.Errorf("span kind = %v, want server", first.SpanKind)
	}
	attrs := attrMap(first)
	if got := attrs[AttrKey].AsString(); got != "10.0.0.1" {
		t.Errorf("attr %s = %q, want 10.0.0.1", AttrKey, got)
	}
	if got := attrs[AttrAlgorithm].AsString(); got != "token_bucket" {
		t.Errorf("attr %s = %q, want token_bucket", AttrAlgorithm, got)
	}
	if got := attrs[AttrAllowed].AsBool(); !got {
		t.Errorf("attr %s = false, want true", AttrAllowed)
	}

	// Third span: blocked request.
	blocked := spans[2]
	battrs := attrMap(blocked)
	if got := battrs[AttrAllowed].AsBool(); got {
		t.Errorf("blocked attr %s = true, want false", AttrAllowed)
	}
	if got := battrs[AttrRemaining].AsInt64(); got != 0 {
		t.Errorf("blocked attr %s = %d, want 0", AttrRemaining, got)
	}
	if got := battrs[AttrRetryAfter].AsInt64(); got <= 0 {
		t.Errorf("blocked attr %s = %d, want > 0", AttrRetryAfter, got)
	}
}

func TestGRPCObserver_EmitsSpan(t *testing.T) {
	tr, exporter := setupTracer(t)
	limiter, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(1, 1)),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = limiter.Close() })

	rl := grpcmw.New(limiter, tr.GRPCObserver("token_bucket"))

	info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Call"}
	handler := grpc.UnaryHandler(func(ctx context.Context, req interface{}) (interface{}, error) {
		return req, nil
	})
	unary := rl.Unary()

	// Allowed call.
	if _, err := unary(context.Background(), "req", info, handler); err != nil {
		t.Fatalf("call 1: %v", err)
	}
	// Blocked call (limit 1).
	if _, err := unary(context.Background(), "req", info, handler); err == nil {
		t.Fatal("call 2: expected rejection")
	}

	spans := exporter.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("got %d spans, want 2", len(spans))
	}

	allowed := spans[0]
	if allowed.Name != "golimiter.grpc" {
		t.Errorf("span name = %q, want golimiter.grpc", allowed.Name)
	}
	attrs := attrMap(allowed)
	if got := attrs[AttrKey].AsString(); got != "/test.Service/Call" {
		t.Errorf("attr %s = %q, want /test.Service/Call", AttrKey, got)
	}
	if got := attrs[AttrAllowed].AsBool(); !got {
		t.Errorf("attr %s = false, want true", AttrAllowed)
	}
	if allowed.Status.Code != codes.Ok {
		t.Errorf("allowed span status = %v, want Ok", allowed.Status.Code)
	}

	blocked := spans[1]
	battrs := attrMap(blocked)
	if got := battrs[AttrAllowed].AsBool(); got {
		t.Errorf("blocked attr %s = true, want false", AttrAllowed)
	}
	// For gRPC, a rejection is an error status to the client.
	if blocked.Status.Code != codes.Error {
		t.Errorf("blocked span status = %v, want Error", blocked.Status.Code)
	}
}
