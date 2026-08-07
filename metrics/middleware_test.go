package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/atop0914/golimiter"
	grpcmw "github.com/atop0914/golimiter/middleware/grpc"
	httpmw "github.com/atop0914/golimiter/middleware/http"
	"google.golang.org/grpc"
)

func newMetricsLimiter(t *testing.T, rate float64, burst int) (*golimiter.Limiter, *Metrics) {
	t.Helper()
	m := New(WithNamespace("golimiter_test"))
	l, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(rate, burst)),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l, m
}

func TestHTTPMiddlewareOption_RecordsAllowedAndBlocked(t *testing.T) {
	l, m := newMetricsLimiter(t, 2, 2)

	mw := httpmw.New(l, httpmw.WithIPKey(), m.HTTPMiddlewareOption("token_bucket"))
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
		t.Fatalf("request 1 status = %d, want 200", code)
	}
	if code := do(); code != http.StatusOK {
		t.Fatalf("request 2 status = %d, want 200", code)
	}
	if code := do(); code != http.StatusTooManyRequests {
		t.Fatalf("request 3 status = %d, want 429", code)
	}

	text := gatherText(t, m)
	if !strings.Contains(text, `golimiter_test_requests_total{algorithm="token_bucket",key="10.0.0.1"} 3`) {
		t.Errorf("http requests_total not recorded:\n%s", text)
	}
	if !strings.Contains(text, `golimiter_test_blocked_total{algorithm="token_bucket",key="10.0.0.1"} 1`) {
		t.Errorf("http blocked_total not recorded:\n%s", text)
	}
	if !strings.Contains(text, `golimiter_test_request_duration_seconds_count{algorithm="token_bucket",allowed="true",key="10.0.0.1"} 2`) {
		t.Errorf("http duration (allowed) not recorded:\n%s", text)
	}
	if !strings.Contains(text, `golimiter_test_request_duration_seconds_count{algorithm="token_bucket",allowed="false",key="10.0.0.1"} 1`) {
		t.Errorf("http duration (blocked) not recorded:\n%s", text)
	}
}

func TestGRPCObserver_UnaryRecordsAllowedAndBlocked(t *testing.T) {
	l, m := newMetricsLimiter(t, 2, 2)
	rl := grpcmw.New(l, m.GRPCObserver("token_bucket"))

	info := &grpc.UnaryServerInfo{FullMethod: "/test.Service/Call"}
	handler := grpc.UnaryHandler(func(ctx context.Context, req interface{}) (interface{}, error) {
		return req, nil
	})

	unary := rl.Unary()
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := unary(ctx, "req", info, handler); err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
	}
	for i := 0; i < 2; i++ {
		if _, err := unary(ctx, "req", info, handler); err == nil {
			t.Fatalf("call %d: expected rejection", i+3)
		}
	}

	text := gatherText(t, m)
	if !strings.Contains(text, `golimiter_test_requests_total{algorithm="token_bucket",key="/test.Service/Call"} 4`) {
		t.Errorf("grpc unary requests_total not recorded:\n%s", text)
	}
	if !strings.Contains(text, `golimiter_test_blocked_total{algorithm="token_bucket",key="/test.Service/Call"} 2`) {
		t.Errorf("grpc unary blocked_total not recorded:\n%s", text)
	}
}

func TestGRPCObserver_StreamRecordsAllowedAndBlocked(t *testing.T) {
	l, m := newMetricsLimiter(t, 1, 1)
	rl := grpcmw.New(l, m.GRPCObserver("token_bucket"))

	info := &grpc.StreamServerInfo{FullMethod: "/test.Service/Watch", IsClientStream: false, IsServerStream: true}
	stream := rl.Stream()
	okHandler := func(srv interface{}, ss grpc.ServerStream) error { return nil }

	// First stream: allowed.
	if err := stream(nil, &fakeServerStream{ctx: context.Background()}, info, okHandler); err != nil {
		t.Fatalf("stream call 1: %v", err)
	}
	// Second stream: rejected (limit 1 per key).
	if err := stream(nil, &fakeServerStream{ctx: context.Background()}, info, okHandler); err == nil {
		t.Fatal("stream call 2: expected rejection")
	}

	text := gatherText(t, m)
	if !strings.Contains(text, `golimiter_test_requests_total{algorithm="token_bucket",key="/test.Service/Watch"} 2`) {
		t.Errorf("grpc stream requests_total not recorded:\n%s", text)
	}
	if !strings.Contains(text, `golimiter_test_blocked_total{algorithm="token_bucket",key="/test.Service/Watch"} 1`) {
		t.Errorf("grpc stream blocked_total not recorded:\n%s", text)
	}
}

// fakeServerStream implements grpc.ServerStream minimally.
type fakeServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (f *fakeServerStream) Context() context.Context { return f.ctx }
