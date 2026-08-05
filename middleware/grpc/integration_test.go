package grpcmw

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atop0914/golimiter"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/emptypb"
)

// --- test service (registered manually, no protoc needed) ---

type testService interface{}

type testServiceImpl struct{}

var testServiceDesc = &grpc.ServiceDesc{
	ServiceName: "test.RateLimit",
	HandlerType: (*testService)(nil),
	Methods: []grpc.MethodDesc{
		{
			MethodName: "Ping",
			Handler: func(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
				in := new(emptypb.Empty)
				if err := dec(in); err != nil {
					return nil, err
				}
				if interceptor == nil {
					return &emptypb.Empty{}, nil
				}
				info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/test.RateLimit/Ping"}
				handler := func(ctx context.Context, req interface{}) (interface{}, error) {
					return &emptypb.Empty{}, nil
				}
				return interceptor(ctx, in, info, handler)
			},
		},
		{
			MethodName: "Other",
			Handler: func(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
				in := new(emptypb.Empty)
				if err := dec(in); err != nil {
					return nil, err
				}
				if interceptor == nil {
					return &emptypb.Empty{}, nil
				}
				info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/test.RateLimit/Other"}
				handler := func(ctx context.Context, req interface{}) (interface{}, error) {
					return &emptypb.Empty{}, nil
				}
				return interceptor(ctx, in, info, handler)
			},
		},
	},
	Streams: []grpc.StreamDesc{
		{
			StreamName:    "Watch",
			Handler:       func(srv interface{}, stream grpc.ServerStream) error { return nil },
			ServerStreams: true,
		},
	},
	Metadata: "test.proto",
}

// --- bufconn harness ---

type harness struct {
	conn *grpc.ClientConn
	srv  *grpc.Server
	lis  *bufconn.Listener
}

func newHarness(t *testing.T, mw *Interceptor) *harness {
	t.Helper()
	lis := bufconn.Listen(1024 * 1024)
	opts := []grpc.ServerOption{
		grpc.ChainUnaryInterceptor(mw.Unary()),
		grpc.ChainStreamInterceptor(mw.Stream()),
	}
	srv := grpc.NewServer(opts...)
	srv.RegisterService(testServiceDesc, &testServiceImpl{})

	go func() {
		_ = srv.Serve(lis)
	}()
	t.Cleanup(func() { srv.Stop() })

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, target string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return &harness{conn: conn, srv: srv, lis: lis}
}

func (h *harness) ping(ctx context.Context, opts ...grpc.CallOption) error {
	return h.conn.Invoke(ctx, "/test.RateLimit/Ping", &emptypb.Empty{}, &emptypb.Empty{}, opts...)
}

func TestIntegration_Unary_Allow(t *testing.T) {
	mw := New(newTestLimiter(t, 10, 10))
	h := newHarness(t, mw)

	if err := h.ping(context.Background()); err != nil {
		t.Fatalf("ping should succeed: %v", err)
	}
}

func TestIntegration_Unary_Deny(t *testing.T) {
	mw := New(newTestLimiter(t, 1, 1))
	h := newHarness(t, mw)

	if err := h.ping(context.Background()); err != nil {
		t.Fatalf("first ping should succeed: %v", err)
	}
	err := h.ping(context.Background())
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("second ping code = %v, want %v", status.Code(err), codes.ResourceExhausted)
	}
	if status.Convert(err).Message() == "" {
		t.Fatal("rejection should carry a message")
	}
}

func TestIntegration_Unary_Headers(t *testing.T) {
	mw := New(newTestLimiter(t, 10, 10))
	h := newHarness(t, mw)

	var header metadata.MD
	var trailer metadata.MD
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := h.ping(ctx, grpc.Header(&header), grpc.Trailer(&trailer)); err != nil {
		t.Fatalf("ping failed: %v", err)
	}

	if got := header.Get(MetadataLimit); len(got) == 0 || got[0] != "10" {
		t.Fatalf("x-ratelimit-limit = %v, want 10", got)
	}
	if got := header.Get(MetadataRemaining); len(got) == 0 || got[0] != "9" {
		t.Fatalf("x-ratelimit-remaining = %v, want 9", got)
	}
	if got := header.Get(MetadataReset); len(got) == 0 || got[0] == "" {
		t.Fatalf("x-ratelimit-reset = %v, want non-empty", got)
	}
}

func TestIntegration_Unary_RejectHeadersAndTrailer(t *testing.T) {
	mw := New(newTestLimiter(t, 1, 1))
	h := newHarness(t, mw)

	var header metadata.MD
	var trailer metadata.MD
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := h.ping(ctx, grpc.Header(&header), grpc.Trailer(&trailer)); err != nil {
		t.Fatalf("first ping failed: %v", err)
	}
	err := h.ping(ctx, grpc.Header(&header), grpc.Trailer(&trailer))
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("second ping code = %v, want %v", status.Code(err), codes.ResourceExhausted)
	}

	if got := header.Get(MetadataRetryAfter); len(got) == 0 || got[0] == "" {
		t.Fatalf("retry-after header = %v, want non-empty", got)
	}
	if got := trailer.Get(TrailerRetryPushbackMs); len(got) == 0 || got[0] == "" {
		t.Fatalf("grpc-retry-pushback-ms trailer = %v, want non-empty", got)
	}

	// The status must embed a RetryInfo detail for gRPC-aware clients.
	st := status.Convert(err)
	found := false
	for _, d := range st.Details() {
		if ri, ok := d.(*errdetails.RetryInfo); ok {
			found = true
			if ri.RetryDelay == nil {
				t.Fatal("RetryDelay is nil")
			}
			// TokenBucket deficit gives ~0.999s for rate=1; require a
			// meaningful positive delay but not an absurd one.
			if d := ri.RetryDelay.AsDuration(); d < 500*time.Millisecond || d > 10*time.Second {
				t.Fatalf("RetryDelay = %v, want within [500ms, 10s]", d)
			}
		}
	}
	if !found {
		t.Fatal("no RetryInfo detail in rejection status")
	}
}

func TestIntegration_Unary_MetadataKeyIsolation(t *testing.T) {
	// Two clients share one limiter; keys come from x-api-key metadata.
	mw := New(newTestLimiter(t, 2, 2), WithHeaderKey("x-api-key"))
	h := newHarness(t, mw)

	alice := metadata.AppendToOutgoingContext(context.Background(), "x-api-key", "alice")
	bob := metadata.AppendToOutgoingContext(context.Background(), "x-api-key", "bob")

	for i := 0; i < 2; i++ {
		if err := h.ping(alice); err != nil {
			t.Fatalf("alice call %d should succeed: %v", i, err)
		}
	}
	// alice exhausted...
	if err := h.ping(alice); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("alice 3rd call = %v, want ResourceExhausted", err)
	}
	// ...but bob is unaffected.
	if err := h.ping(bob); err != nil {
		t.Fatalf("bob call should succeed: %v", err)
	}
}

func TestIntegration_Unary_Concurrent(t *testing.T) {
	// burst=10, rate=1: 20 concurrent calls -> exactly 10 allowed,
	// 10 rejected with ResourceExhausted.
	mw := New(newTestLimiter(t, 1, 10))
	h := newHarness(t, mw)

	const total = 20
	var allowed, rejected int32
	var wg sync.WaitGroup
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := h.ping(context.Background())
			switch status.Code(err) {
			case codes.OK:
				atomic.AddInt32(&allowed, 1)
			case codes.ResourceExhausted:
				atomic.AddInt32(&rejected, 1)
			default:
				t.Errorf("unexpected code %v", status.Code(err))
			}
		}()
	}
	wg.Wait()

	if allowed != 10 {
		t.Fatalf("allowed = %d, want 10", allowed)
	}
	if rejected != 10 {
		t.Fatalf("rejected = %d, want 10", rejected)
	}
}

func TestIntegration_Stream_Deny(t *testing.T) {
	mw := New(newTestLimiter(t, 1, 1))
	h := newHarness(t, mw)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// First stream opens fine.
	stream, err := h.conn.NewStream(ctx, &grpc.StreamDesc{ServerStreams: true}, "/test.RateLimit/Watch")
	if err != nil {
		t.Fatalf("first stream: %v", err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatalf("CloseSend: %v", err)
	}
	if err := stream.RecvMsg(&emptypb.Empty{}); err == nil {
		t.Fatal("expected EOF on first stream")
	}

	// Second stream hits the limit.
	stream, err = h.conn.NewStream(ctx, &grpc.StreamDesc{ServerStreams: true}, "/test.RateLimit/Watch")
	if err != nil {
		t.Fatalf("second stream: %v", err)
	}
	_ = stream.CloseSend()
	err = stream.RecvMsg(&emptypb.Empty{})
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("second stream code = %v, want %v", status.Code(err), codes.ResourceExhausted)
	}
}

func TestIntegration_Unary_HeadersDisabled(t *testing.T) {
	mw := New(newTestLimiter(t, 10, 10), WithLimitHeaders(false))
	h := newHarness(t, mw)

	var header metadata.MD
	if err := h.ping(context.Background(), grpc.Header(&header)); err != nil {
		t.Fatalf("ping failed: %v", err)
	}
	if got := header.Get(MetadataLimit); len(got) != 0 {
		t.Fatalf("x-ratelimit-limit = %v, want none", got)
	}
}

// TestIntegration_RetryInfoRoundTrip verifies the RetryDelay value sent
// by the server matches the client-side parsed duration.
func TestIntegration_RetryInfoRoundTrip(t *testing.T) {
	mw := New(newTestLimiter(t, 1, 1))
	h := newHarness(t, mw)

	if err := h.ping(context.Background()); err != nil {
		t.Fatalf("first ping: %v", err)
	}
	err := h.ping(context.Background())
	st := status.Convert(err)
	for _, d := range st.Details() {
		if ri, ok := d.(*errdetails.RetryInfo); ok {
			dur := ri.RetryDelay.AsDuration()
			// ~0.999s deficit for rate=1; accept 900ms-1.5s and require
			// the sub-second part to be carried correctly (nanos != 0
			// would mean truncation is not happening).
			if dur < 900*time.Millisecond || dur > 1500*time.Millisecond {
				t.Fatalf("RetryDelay = %v, want within [900ms, 1500ms]", dur)
			}
			return
		}
	}
	t.Fatal("no RetryInfo detail found")
}

func TestIntegration_FailOpen_PassesThrough(t *testing.T) {
	l, err := golimiter.New(
		golimiter.WithAlgorithm(failingAlgo{}),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("new limiter: %v", err)
	}
	mw := New(l, WithFailOpen(true))
	h := newHarness(t, mw)

	if err := h.ping(context.Background()); err != nil {
		t.Fatalf("fail-open ping should pass: %v", err)
	}
}

func TestIntegration_KeyFromMethod(t *testing.T) {
	// Default MethodKey: add a second method with the same limiter and
	// verify they are limited independently.
	mw := New(newTestLimiter(t, 1, 1))
	h := newHarness(t, mw)

	if err := h.ping(context.Background()); err != nil {
		t.Fatalf("first ping: %v", err)
	}
	if err := h.conn.Invoke(context.Background(), "/test.RateLimit/Other", &emptypb.Empty{}, &emptypb.Empty{}); err != nil {
		t.Fatalf("other method should have its own quota: %v", err)
	}
}
