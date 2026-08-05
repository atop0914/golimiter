package grpcmw

import (
	"context"
	"testing"

	"github.com/atop0914/golimiter"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// contextWithAPIKey builds an incoming context carrying an x-api-key
// metadata value.
func contextWithAPIKey(key string) context.Context {
	return metadata.NewIncomingContext(context.Background(),
		metadata.Pairs("x-api-key", key))
}

// BenchmarkUnary_Allowed measures the interceptor overhead for an
// allowed call using a direct (non-network) invocation.
func BenchmarkUnary_Allowed(b *testing.B) {
	l, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(1000000, 1000000)),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		b.Fatal(err)
	}
	i := New(l)
	info := &grpc.UnaryServerInfo{FullMethod: "/test.RateLimit/Ping"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return &struct{}{}, nil
	}
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		if _, err := i.Unary()(ctx, nil, info, handler); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkUnary_Denied measures the interceptor overhead for a
// rejected call (limiter refuses, interceptor builds the status).
func BenchmarkUnary_Denied(b *testing.B) {
	l, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(1, 1)),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		b.Fatal(err)
	}
	i := New(l)
	info := &grpc.UnaryServerInfo{FullMethod: "/test.RateLimit/Ping"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return &struct{}{}, nil
	}
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		_, _ = i.Unary()(ctx, nil, info, handler)
	}
}

// BenchmarkUnary_HeaderKeyAllowed measures key extraction from gRPC
// metadata plus an allowed check.
func BenchmarkUnary_HeaderKeyAllowed(b *testing.B) {
	l, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(1000000, 1000000)),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		b.Fatal(err)
	}
	i := New(l, WithHeaderKey("x-api-key"))
	info := &grpc.UnaryServerInfo{FullMethod: "/test.RateLimit/Ping"}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return &struct{}{}, nil
	}
	ctx := contextWithAPIKey("client-42")

	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		if _, err := i.Unary()(ctx, nil, info, handler); err != nil {
			b.Fatal(err)
		}
	}
}
