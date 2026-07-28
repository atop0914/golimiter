package golimiter

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func BenchmarkSlidingWindowLog_Allow(b *testing.B) {
	ctx := context.Background()

	for _, limit := range []int64{10, 100, 1000} {
		b.Run(fmt.Sprintf("maxReqs=%d", limit), func(b *testing.B) {
			sw := NewSlidingWindowLog(limit, time.Second)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				sw.Allow(ctx, "bench-key", nil)
			}
		})
	}
}

func BenchmarkSlidingWindowLog_AllowParallel(b *testing.B) {
	ctx := context.Background()
	sw := NewSlidingWindowLog(100000, time.Second)

	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			key := fmt.Sprintf("key-%d", i%1000)
			sw.Allow(ctx, key, nil)
			i++
		}
	})
}

func BenchmarkSlidingWindowLog_WindowSlide(b *testing.B) {
	ctx := context.Background()
	sw := NewSlidingWindowLog(1000, 100*time.Millisecond)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sw.Allow(ctx, "slide-key", nil)
		// Prune happens naturally in Allow().
	}
}

func BenchmarkLimiter_SlidingWindowLog(b *testing.B) {
	l, _ := New(
		WithAlgorithm(NewSlidingWindowLog(100000, time.Second)),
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
