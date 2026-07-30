package golimiter

import (
	"context"
	"fmt"
	"testing"
)

func BenchmarkLeakyBucket_Allow(b *testing.B) {
	ctx := context.Background()

	for _, cap := range []int{10, 100, 1000} {
		b.Run(fmt.Sprintf("capacity=%d", cap), func(b *testing.B) {
			lb := NewLeakyBucket(1000, cap)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				lb.Allow(ctx, "bench-key", nil)
			}
		})
	}
}

func BenchmarkLeakyBucket_AllowParallel(b *testing.B) {
	ctx := context.Background()
	lb := NewLeakyBucket(100000, 1000)

	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			key := fmt.Sprintf("key-%d", i%1000)
			lb.Allow(ctx, key, nil)
			i++
		}
	})
}

func BenchmarkLeakyBucket_FullBucket(b *testing.B) {
	ctx := context.Background()
	lb := NewLeakyBucket(1, b.N)
	// Fill the bucket.
	for i := 0; i < b.N; i++ {
		lb.Allow(ctx, "bench-key", nil)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lb.Allow(ctx, "bench-key", nil)
	}
}

func BenchmarkLeakyBucket_CompareWithTokenBucket(b *testing.B) {
	ctx := context.Background()

	b.Run("LeakyBucket/default", func(b *testing.B) {
		lb := NewLeakyBucket(100000, 1000)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			lb.Allow(ctx, "bench-key", nil)
		}
	})

	b.Run("TokenBucket/default", func(b *testing.B) {
		tb := NewTokenBucket(100000, 1000)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			tb.Allow(ctx, "bench-key", nil)
		}
	})
}

func BenchmarkLimiter_LeakyBucket(b *testing.B) {
	l, _ := New(
		WithAlgorithm(NewLeakyBucket(100000, 1000)),
	)
	defer l.Close()
	ctx := context.Background()

	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			key := fmt.Sprintf("key-%d", i%1000)
			l.Allow(ctx, key)
			i++
		}
	})
}

func BenchmarkLeakyBucket_WaterLevel(b *testing.B) {
	// Benchmark to show how the number of requests in the bucket affects performance.
	ctx := context.Background()

	b.Run("empty-bucket", func(b *testing.B) {
		lb := NewLeakyBucket(float64(b.N), b.N)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			lb.Allow(ctx, "key", nil)
		}
	})

	b.Run("full-bucket-denied", func(b *testing.B) {
		lb := NewLeakyBucket(1, 1)
		lb.Allow(ctx, "key", nil) // fill bucket
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			lb.Allow(ctx, "key", nil)
		}
	})
}
