package golimiter

import (
	"context"
	"strconv"
	"testing"
	"time"
)

// BenchmarkAlgorithms_Allow compares all five algorithms under identical
// conditions: a sustained rate of 10000 req/s with burst capacity, using a
// single key. This measures the happy-path (allowed) overhead of each
// algorithm's bookkeeping.
func BenchmarkAlgorithms_Allow(b *testing.B) {
	ctx := context.Background()

	benchmarks := []struct {
		name string
		algo Algorithm
	}{
		{"TokenBucket", NewTokenBucket(10000, 1000)},
		{"SlidingWindowLog", NewSlidingWindowLog(10000, time.Second)},
		{"SlidingWindowCounter", NewSlidingWindowCounter(10000, time.Second)},
		{"LeakyBucket", NewLeakyBucket(10000, 1000)},
		{"GCRA", NewGCRA(10000, 1000)},
	}

	for _, bm := range benchmarks {
		b.Run(bm.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				bm.algo.Allow(ctx, "bench-key", nil)
			}
		})
	}
}

// BenchmarkAlgorithms_Denied measures the rejected path: the limit is
// exhausted up front, so every call must be denied with retry-after info.
func BenchmarkAlgorithms_Denied(b *testing.B) {
	ctx := context.Background()

	benchmarks := []struct {
		name string
		algo Algorithm
	}{
		{"TokenBucket", NewTokenBucket(1, 1)},
		{"SlidingWindowLog", NewSlidingWindowLog(1, time.Second)},
		{"SlidingWindowCounter", NewSlidingWindowCounter(1, time.Second)},
		{"LeakyBucket", NewLeakyBucket(1, 1)},
		{"GCRA", NewGCRA(1, 1)},
	}

	for _, bm := range benchmarks {
		b.Run(bm.name, func(b *testing.B) {
			// Drain the single available slot.
			bm.algo.Allow(ctx, "bench-key", nil)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				bm.algo.Allow(ctx, "bench-key", nil)
			}
		})
	}
}

// BenchmarkAlgorithms_Parallel compares all five algorithms under
// concurrent load with a working set of 1000 distinct keys.
func BenchmarkAlgorithms_Parallel(b *testing.B) {
	ctx := context.Background()

	benchmarks := []struct {
		name string
		algo Algorithm
	}{
		{"TokenBucket", NewTokenBucket(1000000, 1000000)},
		{"SlidingWindowLog", NewSlidingWindowLog(1000000, time.Second)},
		{"SlidingWindowCounter", NewSlidingWindowCounter(1000000, time.Second)},
		{"LeakyBucket", NewLeakyBucket(1000000, 1000000)},
		{"GCRA", NewGCRA(1000000, 1000000)},
	}

	for _, bm := range benchmarks {
		b.Run(bm.name, func(b *testing.B) {
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				i := 0
				for pb.Next() {
					key := "key-" + strconv.Itoa(i%1000)
					bm.algo.Allow(ctx, key, nil)
					i++
				}
			})
		})
	}
}

// BenchmarkAll is the headline benchmark: every algorithm on a single key,
// high rate, no exhaustion. Output is used for the README performance table.
func BenchmarkAll(b *testing.B) {
	ctx := context.Background()

	algorithms := []struct {
		name string
		algo Algorithm
	}{
		{"TokenBucket", NewTokenBucket(100000, 100000)},
		{"SlidingWindowLog", NewSlidingWindowLog(100000, time.Second)},
		{"SlidingWindowCounter", NewSlidingWindowCounter(100000, time.Second)},
		{"LeakyBucket", NewLeakyBucket(100000, 100000)},
		{"GCRA", NewGCRA(100000, 100000)},
	}

	for _, a := range algorithms {
		b.Run(a.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				a.algo.Allow(ctx, "key", nil)
			}
		})
	}
}

// BenchmarkLimiter_All compares end-to-end limiter usage (algorithm +
// limiter wrapper + default memory store) across algorithms.
func BenchmarkLimiter_All(b *testing.B) {
	ctx := context.Background()

	algorithms := []struct {
		name string
		algo Algorithm
	}{
		{"TokenBucket", NewTokenBucket(100000, 100000)},
		{"SlidingWindowLog", NewSlidingWindowLog(100000, time.Second)},
		{"SlidingWindowCounter", NewSlidingWindowCounter(100000, time.Second)},
		{"LeakyBucket", NewLeakyBucket(100000, 100000)},
		{"GCRA", NewGCRA(100000, 100000)},
	}

	for _, a := range algorithms {
		b.Run(a.name, func(b *testing.B) {
			l, err := New(WithAlgorithm(a.algo))
			if err != nil {
				b.Fatal(err)
			}
			defer l.Close()

			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				l.Allow(ctx, "key")
			}
		})
	}
}
