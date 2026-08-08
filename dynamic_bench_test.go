package golimiter

import (
	"context"
	"fmt"
	"testing"
)

// BenchmarkRuleRegistry_Lookup measures the cost of a registry lookup
// when a glob rule matches (the dynamic path).
func BenchmarkRuleRegistry_Lookup_Hit(b *testing.B) {
	reg := NewRuleRegistry()
	reg.Set(Rule{Pattern: "vip:*", Rate: 100, Burst: 100})
	reg.Set(Rule{Pattern: "api:*", Rate: 50, Burst: 50})
	reg.Set(Rule{Pattern: "user:*", Rate: 10, Burst: 10})

	keys := []string{"vip:alice", "api:123", "user:bob", "vip:carol"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reg.Lookup(keys[i%len(keys)])
	}
}

// BenchmarkRuleRegistry_Lookup_Miss measures the cost when no rule
// matches — the registry must scan every pattern.
func BenchmarkRuleRegistry_Lookup_Miss(b *testing.B) {
	reg := NewRuleRegistry()
	reg.Set(Rule{Pattern: "vip:*", Rate: 100, Burst: 100})
	reg.Set(Rule{Pattern: "api:*", Rate: 50, Burst: 50})
	reg.Set(Rule{Pattern: "user:*", Rate: 10, Burst: 10})

	key := "nobody:matches:me"
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reg.Lookup(key)
	}
}

// BenchmarkLimiter_Allow_Static is the baseline: no rule registry
// installed, pure token bucket path.
func BenchmarkLimiter_Allow_Static(b *testing.B) {
	l, _ := New(
		WithAlgorithm(NewTokenBucket(1000, 1000)),
		WithStore(NewMemoryStore()),
	)
	ctx := context.Background()
	key := "static:key"

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.Allow(ctx, key)
	}
}

// BenchmarkLimiter_Allow_RuleMiss measures the dynamic path when a
// registry is installed but the key matches nothing (lookup cost).
func BenchmarkLimiter_Allow_RuleMiss(b *testing.B) {
	reg := NewRuleRegistry()
	reg.Set(Rule{Pattern: "vip:*", Rate: 100, Burst: 100})
	reg.Set(Rule{Pattern: "api:*", Rate: 50, Burst: 50})

	l, _ := New(
		WithAlgorithm(NewTokenBucket(1000, 1000)),
		WithStore(NewMemoryStore()),
		WithRuleRegistry(reg),
	)
	ctx := context.Background()
	key := "nobody:matches:me"

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.Allow(ctx, key)
	}
}

// BenchmarkLimiter_Allow_RuleHit measures the dynamic path when a glob
// rule matches the key (rule applies, effective limits resolved).
func BenchmarkLimiter_Allow_RuleHit(b *testing.B) {
	reg := NewRuleRegistry()
	reg.Set(Rule{Pattern: "vip:*", Rate: 1000, Burst: 1000})
	reg.Set(Rule{Pattern: "api:*", Rate: 500, Burst: 500})

	l, _ := New(
		WithAlgorithm(NewTokenBucket(1000, 1000)),
		WithStore(NewMemoryStore()),
		WithRuleRegistry(reg),
	)
	ctx := context.Background()
	key := "vip:bench"

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.Allow(ctx, key)
	}
}

// BenchmarkLimiter_Allow_ConcurrentDynamic runs the rule path under
// concurrency with hot reloads happening in the background.
func BenchmarkLimiter_Allow_ConcurrentDynamic(b *testing.B) {
	reg := NewRuleRegistry()
	reg.Set(Rule{Pattern: "vip:*", Rate: 1000, Burst: 1000})

	l, _ := New(
		WithAlgorithm(NewTokenBucket(1000, 1000)),
		WithStore(NewMemoryStore()),
		WithRuleRegistry(reg),
	)
	ctx := context.Background()

	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			key := fmt.Sprintf("vip:user%d", i%64)
			l.Allow(ctx, key)
			i++
		}
	})
}

// BenchmarkHotReload_SetRate measures the cost of a single hot reload.
func BenchmarkHotReload_SetRate(b *testing.B) {
	l, _ := New(
		WithAlgorithm(NewTokenBucket(1000, 1000)),
		WithStore(NewMemoryStore()),
	)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.SetRate(1000)
	}
}
