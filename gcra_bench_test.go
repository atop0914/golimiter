package golimiter

import (
	"context"
	"fmt"
	"testing"
)

func BenchmarkGCRA_Allow(b *testing.B) {
	ctx := context.Background()

	for _, burst := range []int{10, 100, 1000} {
		b.Run(fmt.Sprintf("burst=%d", burst), func(b *testing.B) {
			g := NewGCRA(100000, burst)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				g.Allow(ctx, "bench-key", nil)
			}
		})
	}
}

func BenchmarkGCRA_AllowParallel(b *testing.B) {
	ctx := context.Background()
	g := NewGCRA(100000, 1000)

	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			key := fmt.Sprintf("key-%d", i%1000)
			g.Allow(ctx, key, nil)
			i++
		}
	})
}

func BenchmarkGCRA_Denied(b *testing.B) {
	ctx := context.Background()
	g := NewGCRA(1, 1)
	g.Allow(ctx, "bench-key", nil) // drain the single slot

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		g.Allow(ctx, "bench-key", nil)
	}
}

func BenchmarkGCRA_CompareWithTokenBucket(b *testing.B) {
	ctx := context.Background()

	b.Run("GCRA/default", func(b *testing.B) {
		g := NewGCRA(100000, 1000)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			g.Allow(ctx, "bench-key", nil)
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

func BenchmarkLimiter_GCRA(b *testing.B) {
	l, _ := New(
		WithAlgorithm(NewGCRA(100000, 1000)),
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
