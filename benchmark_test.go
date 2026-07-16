package golimiter

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

func BenchmarkTokenBucket_Allow(b *testing.B) {
	ctx := context.Background()

	for _, burst := range []int{1, 10, 100, 1000} {
		b.Run(fmt.Sprintf("burst=%d", burst), func(b *testing.B) {
			tb := NewTokenBucket(float64(burst*10), burst)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tb.Allow(ctx, "bench-key", nil)
			}
		})
	}
}

func BenchmarkTokenBucket_AllowParallel(b *testing.B) {
	ctx := context.Background()
	tb := NewTokenBucket(100000, 100000)

	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			key := fmt.Sprintf("key-%d", i%1000)
			tb.Allow(ctx, key, nil)
			i++
		}
	})
}

func BenchmarkMemoryStore_GetSet(b *testing.B) {
	store := NewMemoryStore()
	ctx := context.Background()
	state := &State{Count: 1}

	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			key := fmt.Sprintf("key-%d", i%1000)
			store.Set(ctx, key, state, 0)
			store.Get(ctx, key)
			i++
		}
	})
}

func BenchmarkMemoryStore_Increment(b *testing.B) {
	store := NewMemoryStore()
	ctx := context.Background()

	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			key := fmt.Sprintf("key-%d", i%1000)
			store.Increment(ctx, key, 1, 0)
			i++
		}
	})
}

func BenchmarkLimiter_Allow(b *testing.B) {
	l, _ := New(
		WithAlgorithm(NewTokenBucket(100000, 100000)),
	)
	defer l.Close()
	ctx := context.Background()

	b.RunParallel(func(pb *testing.PB) {
		var mu sync.Mutex
		i := 0
		for pb.Next() {
			mu.Lock()
			key := fmt.Sprintf("key-%d", i%1000)
			i++
			mu.Unlock()
			l.Allow(ctx, key)
		}
	})
}
