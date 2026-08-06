package redisstore_test

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/atop0914/golimiter"
	"github.com/atop0914/golimiter/store/redis"
	goredis "github.com/redis/go-redis/v9"
)

// benchStore returns a RedisStore backed by a miniredis server.
// Results reflect real TCP round-trips (miniredis speaks the wire protocol),
// so they are end-to-end numbers, not in-process micro-benchmarks.
func benchStore(b *testing.B) (*redisstore.RedisStore, *miniredis.Miniredis) {
	b.Helper()
	mr := miniredis.RunT(b)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr()})
	b.Cleanup(func() { client.Close() })
	return redisstore.New(client), mr
}

func BenchmarkRedisStore_Get(b *testing.B) {
	s, _ := benchStore(b)
	ctx := context.Background()
	state := &golimiter.State{Count: 42, Tokens: 10, WindowStart: time.Now()}
	if err := s.Set(ctx, "bench", state, 0); err != nil {
		b.Fatal(err)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Get(ctx, "bench"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRedisStore_GetNotFound(b *testing.B) {
	s, _ := benchStore(b)
	ctx := context.Background()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Get(ctx, "missing"); err == nil {
			b.Fatal("expected error")
		}
	}
}

func BenchmarkRedisStore_Set(b *testing.B) {
	s, _ := benchStore(b)
	ctx := context.Background()
	state := &golimiter.State{Count: 42, Tokens: 10, WindowStart: time.Now()}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := s.Set(ctx, "bench", state, 0); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRedisStore_Increment(b *testing.B) {
	// NOTE: miniredis recompiles the Lua script on every EVAL/EVALSHA, which
	// dominates the measured cost (~500µs/op, ~200KB/op). Real Redis caches
	// compiled scripts server-side, so production numbers are much closer to
	// the raw INCR command.
	s, _ := benchStore(b)
	ctx := context.Background()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Increment(ctx, "counter", 1, time.Minute); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRedisStore_IncrementParallel(b *testing.B) {
	s, _ := benchStore(b)
	ctx := context.Background()

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := s.Increment(ctx, "counter", 1, time.Minute); err != nil {
				b.Fatal(err)
			}
		}
	})
}
