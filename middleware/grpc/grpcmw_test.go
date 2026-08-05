package grpcmw

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/atop0914/golimiter"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

// unaryCall invokes the interceptor's unary path directly with a canned
// handler, mimicking grpc-go's dispatch.
func unaryCall(t *testing.T, i *Interceptor, ctx context.Context, fullMethod string) (interface{}, error) {
	t.Helper()
	info := &grpc.UnaryServerInfo{FullMethod: fullMethod}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return "ok", nil
	}
	return i.Unary()(ctx, "req", info, handler)
}

// streamCall invokes the interceptor's stream path directly.
func streamCall(t *testing.T, i *Interceptor, ctx context.Context, fullMethod string) error {
	t.Helper()
	info := &grpc.StreamServerInfo{FullMethod: fullMethod}
	handler := func(srv interface{}, ss grpc.ServerStream) error {
		return nil
	}
	return i.Stream()(nil, &fakeServerStream{ctx: ctx}, info, handler)
}

type fakeServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (f *fakeServerStream) Context() context.Context { return f.ctx }

func newTestLimiter(t *testing.T, rate float64, burst int) *golimiter.Limiter {
	t.Helper()
	l, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(rate, burst)),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("new limiter: %v", err)
	}
	return l
}

func TestMethodKey(t *testing.T) {
	got := MethodKey(context.Background(), "/greeter.Greeter/SayHello")
	if got != "/greeter.Greeter/SayHello" {
		t.Fatalf("MethodKey() = %q, want full method", got)
	}
}

func TestHeaderKey(t *testing.T) {
	extract := HeaderKey("x-api-key")
	ctx := metadata.NewIncomingContext(context.Background(),
		metadata.Pairs("x-api-key", "client-42"))

	if got := extract(ctx, "/s.M"); got != "client-42" {
		t.Fatalf("HeaderKey() = %q, want %q", got, "client-42")
	}
}

func TestHeaderKey_CaseInsensitive(t *testing.T) {
	// gRPC lower-cases metadata keys; the extractor must cope.
	extract := HeaderKey("X-Api-Key")
	ctx := metadata.NewIncomingContext(context.Background(),
		metadata.Pairs("x-api-key", "abc"))

	if got := extract(ctx, "/s.M"); got != "abc" {
		t.Fatalf("HeaderKey() = %q, want %q", got, "abc")
	}
}

func TestHeaderKey_Missing(t *testing.T) {
	extract := HeaderKey("x-api-key")
	ctx := metadata.NewIncomingContext(context.Background(),
		metadata.Pairs("authorization", "Bearer t"))

	if got := extract(ctx, "/s.M"); got != "" {
		t.Fatalf("HeaderKey() = %q, want empty", got)
	}
}

func TestUnary_Allow(t *testing.T) {
	i := New(newTestLimiter(t, 10, 10))
	resp, err := unaryCall(t, i, context.Background(), "/s.M")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp != "ok" {
		t.Fatalf("resp = %v, want ok", resp)
	}
}

func TestUnary_Deny(t *testing.T) {
	i := New(newTestLimiter(t, 1, 1))
	if _, err := unaryCall(t, i, context.Background(), "/s.M"); err != nil {
		t.Fatalf("first call should be allowed: %v", err)
	}
	_, err := unaryCall(t, i, context.Background(), "/s.M")
	if err == nil {
		t.Fatal("second call should be rejected")
	}
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("code = %v, want %v", status.Code(err), codes.ResourceExhausted)
	}
}

func TestUnary_Deny_CustomCode(t *testing.T) {
	i := New(newTestLimiter(t, 1, 1), WithCode(codes.Aborted))
	if _, err := unaryCall(t, i, context.Background(), "/s.M"); err != nil {
		t.Fatalf("first call should be allowed: %v", err)
	}
	_, err := unaryCall(t, i, context.Background(), "/s.M")
	if status.Code(err) != codes.Aborted {
		t.Fatalf("code = %v, want %v", status.Code(err), codes.Aborted)
	}
}

func TestUnary_Deny_DenyHandler(t *testing.T) {
	i := New(newTestLimiter(t, 1, 1), WithDenyHandler(
		func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, result *golimiter.Result) (interface{}, error) {
			return nil, status.Error(codes.PermissionDenied, "custom deny")
		},
	))
	if _, err := unaryCall(t, i, context.Background(), "/s.M"); err != nil {
		t.Fatalf("first call should be allowed: %v", err)
	}
	_, err := unaryCall(t, i, context.Background(), "/s.M")
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("code = %v, want %v", status.Code(err), codes.PermissionDenied)
	}
}

func TestUnary_Deny_RetryInfoDetail(t *testing.T) {
	// burst=1, rate=1: the second call is rejected with retry info.
	i := New(newTestLimiter(t, 1, 1))
	if _, err := unaryCall(t, i, context.Background(), "/s.M"); err != nil {
		t.Fatalf("first call should be allowed: %v", err)
	}
	_, err := unaryCall(t, i, context.Background(), "/s.M")
	if err == nil {
		t.Fatal("second call should be rejected")
	}
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("not a status error: %v", err)
	}
	found := false
	for _, d := range st.Details() {
		if ri, ok := d.(*errdetails.RetryInfo); ok {
			found = true
			if ri.RetryDelay == nil {
				t.Fatal("RetryDelay is nil")
			}
			// TokenBucket deficit gives ~0.999s for rate=1; require
			// a meaningful positive delay but not an absurd one.
			if d := ri.RetryDelay.AsDuration(); d < 500*time.Millisecond || d > 10*time.Second {
				t.Fatalf("RetryDelay = %v, want within [500ms, 10s]", d)
			}
		}
	}
	if !found {
		t.Fatal("no RetryInfo detail in rejection status")
	}
}

func TestUnary_MissingKey_Reject(t *testing.T) {
	i := New(newTestLimiter(t, 10, 10), WithKeyExtractor(
		func(ctx context.Context, fullMethod string) string { return "" },
	))
	_, err := unaryCall(t, i, context.Background(), "/s.M")
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("code = %v, want %v", status.Code(err), codes.InvalidArgument)
	}
}

func TestUnary_MissingKey_FailOpen(t *testing.T) {
	i := New(newTestLimiter(t, 10, 10), WithFailOpen(true), WithKeyExtractor(
		func(ctx context.Context, fullMethod string) string { return "" },
	))
	resp, err := unaryCall(t, i, context.Background(), "/s.M")
	if err != nil {
		t.Fatalf("fail-open should pass through: %v", err)
	}
	if resp != "ok" {
		t.Fatalf("resp = %v, want ok", resp)
	}
}

// failingAlgo is an Algorithm that always errors, simulating a
// limiter/store malfunction.
type failingAlgo struct{}

func (failingAlgo) Allow(context.Context, string, golimiter.Store) (*golimiter.Result, error) {
	return nil, errors.New("algo exploded")
}
func (failingAlgo) Reset(context.Context, string, golimiter.Store) error {
	return errors.New("algo exploded")
}

func TestUnary_LimiterError_Reject(t *testing.T) {
	l, err := golimiter.New(
		golimiter.WithAlgorithm(failingAlgo{}),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("new limiter: %v", err)
	}
	i := New(l)
	_, err = unaryCall(t, i, context.Background(), "/s.M")
	if status.Code(err) != codes.Internal {
		t.Fatalf("code = %v, want %v", status.Code(err), codes.Internal)
	}
}

func TestUnary_LimiterError_FailOpen(t *testing.T) {
	l, err := golimiter.New(
		golimiter.WithAlgorithm(failingAlgo{}),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("new limiter: %v", err)
	}
	i := New(l, WithFailOpen(true))
	resp, err := unaryCall(t, i, context.Background(), "/s.M")
	if err != nil {
		t.Fatalf("fail-open should pass through: %v", err)
	}
	if resp != "ok" {
		t.Fatalf("resp = %v, want ok", resp)
	}
}

func TestStream_Allow(t *testing.T) {
	i := New(newTestLimiter(t, 10, 10))
	if err := streamCall(t, i, context.Background(), "/s.M"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStream_Deny(t *testing.T) {
	i := New(newTestLimiter(t, 1, 1))
	if err := streamCall(t, i, context.Background(), "/s.M"); err != nil {
		t.Fatalf("first stream should be allowed: %v", err)
	}
	err := streamCall(t, i, context.Background(), "/s.M")
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("code = %v, want %v", status.Code(err), codes.ResourceExhausted)
	}
}

func TestStream_MissingKey_FailOpen(t *testing.T) {
	i := New(newTestLimiter(t, 10, 10), WithFailOpen(true), WithKeyExtractor(
		func(ctx context.Context, fullMethod string) string { return "" },
	))
	if err := streamCall(t, i, context.Background(), "/s.M"); err != nil {
		t.Fatalf("fail-open should pass through: %v", err)
	}
}

func TestRetryAfterCeiling(t *testing.T) {
	// 1.2s must round up to 2s, not truncate to 1s.
	result := &golimiter.Result{RetryAfter: 1200 * time.Millisecond}
	i := New(newTestLimiter(t, 10, 10))
	secs := retryAfterSeconds(result)
	if secs != 2 {
		t.Fatalf("retryAfterSeconds = %d, want 2", secs)
	}
	if got := i.rejectionStatus(result); got == nil {
		t.Fatal("rejectionStatus() = nil")
	}
}

func TestRejectionStatus_RetryDelayRounding(t *testing.T) {
	st := New(newTestLimiter(t, 10, 10)).rejectionStatus(&golimiter.Result{RetryAfter: time.Second})
	details := st.Details()
	if len(details) != 1 {
		t.Fatalf("details = %d, want 1", len(details))
	}
	ri, ok := details[0].(*errdetails.RetryInfo)
	if !ok {
		t.Fatalf("detail type = %T, want *errdetails.RetryInfo", details[0])
	}
	want := &durationpb.Duration{Seconds: 1, Nanos: 0}
	if ri.RetryDelay.Seconds != want.Seconds || ri.RetryDelay.Nanos != want.Nanos {
		t.Fatalf("RetryDelay = %v, want %v", ri.RetryDelay, want)
	}
}
