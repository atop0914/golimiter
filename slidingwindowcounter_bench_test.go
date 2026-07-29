package golimiter

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func BenchmarkSlidingWindowCounter_Allow(b *testing.B) {
	ctx := context.Background()

	for _, limit := range []int64{10, 100, 1000} {
		b.Run(fmt.Sprintf("maxReqs=%d", limit), func(b *testing.B) {
			sw := NewSlidingWindowCounter(limit, time.Second)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				sw.Allow(ctx, "bench-key", nil)
			}
		})
	}
}

func BenchmarkSlidingWindowCounter_AllowParallel(b *testing.B) {
	ctx := context.Background()
	sw := NewSlidingWindowCounter(100000, time.Second)

	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			key := fmt.Sprintf("key-%d", i%1000)
			sw.Allow(ctx, key, nil)
			i++
		}
	})
}

func BenchmarkSlidingWindowCounter_WindowTransition(b *testing.B) {
	ctx := context.Background()
	sw := NewSlidingWindowCounter(1000, 100*time.Millisecond)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sw.Allow(ctx, "slide-key", nil)
	}
}

func BenchmarkSlidingWindowCounter_CompareWithLog(b *testing.B) {
	ctx := context.Background()

	b.Run("Counter/default", func(b *testing.B) {
		sw := NewSlidingWindowCounter(100000, time.Second)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sw.Allow(ctx, "bench-key", nil)
		}
	})

	b.Run("Log/default", func(b *testing.B) {
		sw := NewSlidingWindowLog(100000, time.Second)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sw.Allow(ctx, "bench-key", nil)
		}
	})
}

func BenchmarkLimiter_SlidingWindowCounter(b *testing.B) {
	l, _ := New(
		WithAlgorithm(NewSlidingWindowCounter(100000, time.Second)),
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
