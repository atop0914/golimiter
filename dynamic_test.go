package golimiter

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

func ctx() context.Context { return context.Background() }

// countAllowed runs n requests against limiter and returns how many passed.
func countAllowed(t *testing.T, l *Limiter, key string, n int) int {
	t.Helper()
	allowed := 0
	for i := 0; i < n; i++ {
		res, err := l.Allow(ctx(), key)
		if err != nil {
			t.Fatalf("Allow(%q): %v", key, err)
		}
		if res.Allowed {
			allowed++
		}
	}
	return allowed
}

func TestLimiter_SetRate_HotReload(t *testing.T) {
	l, err := New(
		WithAlgorithm(NewTokenBucket(1, 1)),
		WithStore(NewMemoryStore()),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Default rate=1, burst=1: first allowed, second denied.
	if got := countAllowed(t, l, "key", 2); got != 1 {
		t.Fatalf("before reload allowed=%d, want 1", got)
	}

	// Hot reload to rate=10, burst=10. The limiter must NOT be rebuilt.
	if err := l.SetRate(10); err != nil {
		t.Fatalf("SetRate: %v", err)
	}
	if err := l.SetBurst(10); err != nil {
		t.Fatalf("SetBurst: %v", err)
	}

	// A fresh key now gets the full new burst.
	if got := countAllowed(t, l, "fresh-key", 10); got != 10 {
		t.Fatalf("after reload allowed=%d, want 10", got)
	}

	// Invalid updates must be rejected.
	if err := l.SetRate(0); err != ErrInvalidConfig {
		t.Fatalf("SetRate(0) = %v, want ErrInvalidConfig", err)
	}
	if err := l.SetBurst(0); err != ErrInvalidConfig {
		t.Fatalf("SetBurst(0) = %v, want ErrInvalidConfig", err)
	}
	// Limits must be unchanged after rejected updates.
	if got := countAllowed(t, l, "still-key", 11); got != 10 {
		t.Fatalf("after rejected update allowed=%d, want 10", got)
	}
}

func TestLimiter_SetRate_NotConfigurable(t *testing.T) {
	// A plain Algorithm wrapper without Configurable must return an error.
	algo := &nonConfigurableAlgo{}
	l, err := New(WithAlgorithm(algo), WithStore(NewMemoryStore()))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := l.SetRate(10); err != ErrInvalidConfig {
		t.Fatalf("SetRate = %v, want ErrInvalidConfig", err)
	}
	if err := l.SetBurst(10); err != ErrInvalidConfig {
		t.Fatalf("SetBurst = %v, want ErrInvalidConfig", err)
	}
}

// nonConfigurableAlgo is a minimal Algorithm that does NOT implement
// Configurable or RuleAware (no SetRate/SetBurst/SetRules methods).
type nonConfigurableAlgo struct{}

func (a *nonConfigurableAlgo) Allow(_ context.Context, key string, _ Store) (*Result, error) {
	return &Result{Allowed: true, Limit: 1, Remaining: 1}, nil
}

func (a *nonConfigurableAlgo) Reset(_ context.Context, key string, _ Store) error {
	return nil
}

func TestLimiter_RuleOverride_VIP(t *testing.T) {
	reg := NewRuleRegistry()
	reg.Set(Rule{Pattern: "vip:*", Rate: 100, Burst: 10})

	l, err := New(
		WithAlgorithm(NewTokenBucket(1, 1)),
		WithStore(NewMemoryStore()),
		WithRuleRegistry(reg),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Normal user: default 1/sec burst 1.
	if got := countAllowed(t, l, "user:1", 2); got != 1 {
		t.Fatalf("normal user allowed=%d, want 1", got)
	}

	// VIP user: rule grants burst 10.
	if got := countAllowed(t, l, "vip:1", 10); got != 10 {
		t.Fatalf("vip allowed=%d, want 10", got)
	}

	// The result Limit must reflect the rule's burst.
	res, err := l.Allow(ctx(), "vip:2")
	if err != nil {
		t.Fatalf("Allow: %v", err)
	}
	if res.Limit != 10 {
		t.Fatalf("vip Limit=%d, want 10", res.Limit)
	}
}

func TestLimiter_SetRules_AtRuntime(t *testing.T) {
	l, _ := New(
		WithAlgorithm(NewTokenBucket(1, 1)),
		WithStore(NewMemoryStore()),
	)

	// No rules yet: everyone gets 1/sec.
	if got := countAllowed(t, l, "pro:1", 2); got != 1 {
		t.Fatalf("before rules allowed=%d, want 1", got)
	}

	// Install rules at runtime — no rebuild.
	reg := NewRuleRegistry()
	reg.Set(Rule{Pattern: "pro:*", Rate: 100, Burst: 5})
	if err := l.SetRules(reg); err != nil {
		t.Fatalf("SetRules: %v", err)
	}

	if got := countAllowed(t, l, "pro:2", 5); got != 5 {
		t.Fatalf("pro with rules allowed=%d, want 5", got)
	}

	// Clear rules again: back to defaults.
	if err := l.SetRules(nil); err != nil {
		t.Fatalf("SetRules(nil): %v", err)
	}
	if got := countAllowed(t, l, "pro:3", 2); got != 1 {
		t.Fatalf("after clearing rules allowed=%d, want 1", got)
	}
}

func TestLimiter_SetRules_NotRuleAware(t *testing.T) {
	l, _ := New(WithAlgorithm(&nonConfigurableAlgo{}), WithStore(NewMemoryStore()))
	if err := l.SetRules(NewRuleRegistry()); err != ErrInvalidConfig {
		t.Fatalf("SetRules = %v, want ErrInvalidConfig", err)
	}
}

func TestRuleRegistry_TTLExpiryWithLimiter(t *testing.T) {
	reg := NewRuleRegistry()
	reg.Set(Rule{Pattern: "promo:*", Rate: 100, Burst: 100, TTL: 50 * time.Millisecond})

	l, _ := New(
		WithAlgorithm(NewTokenBucket(1, 1)),
		WithStore(NewMemoryStore()),
		WithRuleRegistry(reg),
	)

	// While the rule is alive, promo keys get the boosted burst.
	if got := countAllowed(t, l, "promo:1", 20); got != 20 {
		t.Fatalf("promo during TTL allowed=%d, want 20", got)
	}

	time.Sleep(80 * time.Millisecond)

	// Rule expired: promo keys fall back to default limits.
	if got := countAllowed(t, l, "promo:2", 2); got != 1 {
		t.Fatalf("promo after TTL allowed=%d, want 1 (default)", got)
	}
}

// TestRuleOverride_AllAlgorithms verifies per-key rule overrides work
// for every built-in algorithm.
func TestRuleOverride_AllAlgorithms(t *testing.T) {
	type makeAlgo func() Algorithm
	algos := map[string]makeAlgo{
		"tokenbucket": func() Algorithm { return NewTokenBucket(1, 1) },
		// slowRate (1e-12) keeps leak below float64 ULP during the test,
		// so capacity=1 really limits to 1 request (see leakybucket_test.go).
		"leakybucket": func() Algorithm { return NewLeakyBucket(slowRate, 1) },
		"gcra":        func() Algorithm { return NewGCRA(1, 1) },
		"swl":         func() Algorithm { return NewSlidingWindowLog(1, time.Second) },
		"swc":         func() Algorithm { return NewSlidingWindowCounter(1, time.Second) },
	}

	for name, mk := range algos {
		t.Run(name, func(t *testing.T) {
			reg := NewRuleRegistry()
			reg.Set(Rule{Pattern: "vip:*", Rate: 100, Burst: 5})

			l, err := New(
				WithAlgorithm(mk()),
				WithStore(NewMemoryStore()),
				WithRuleRegistry(reg),
			)
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			// Default key: burst 1.
			if got := countAllowed(t, l, "user:1", 2); got != 1 {
				t.Fatalf("user allowed=%d, want 1", got)
			}
			// VIP key: rule burst 5.
			if got := countAllowed(t, l, "vip:1", 5); got != 5 {
				t.Fatalf("vip allowed=%d, want 5", got)
			}
		})
	}
}

// TestHotReload_AllAlgorithms verifies SetRate/SetBurst on every
// built-in algorithm via the Limiter facade.
func TestHotReload_AllAlgorithms(t *testing.T) {
	type makeAlgo func() Algorithm
	algos := map[string]makeAlgo{
		"tokenbucket": func() Algorithm { return NewTokenBucket(1, 1) },
		"leakybucket": func() Algorithm { return NewLeakyBucket(slowRate, 1) },
		"gcra":        func() Algorithm { return NewGCRA(1, 1) },
		"swl":         func() Algorithm { return NewSlidingWindowLog(1, time.Second) },
		"swc":         func() Algorithm { return NewSlidingWindowCounter(1, time.Second) },
	}

	for name, mk := range algos {
		t.Run(name, func(t *testing.T) {
			l, err := New(WithAlgorithm(mk()), WithStore(NewMemoryStore()))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if err := l.SetBurst(5); err != nil {
				t.Fatalf("SetBurst: %v", err)
			}
			if err := l.SetRate(100); err != nil {
				t.Fatalf("SetRate: %v", err)
			}
			// Fresh key should now get the full burst.
			if got := countAllowed(t, l, "hot:"+name, 5); got != 5 {
				t.Fatalf("after hot reload allowed=%d, want 5", got)
			}
		})
	}
}

func TestDynamicConfig_Concurrent(t *testing.T) {
	reg := NewRuleRegistry()
	reg.Set(Rule{Pattern: "vip:*", Rate: 100, Burst: 100})

	l, err := New(
		WithAlgorithm(NewTokenBucket(5, 5)),
		WithStore(NewMemoryStore()),
		WithRuleRegistry(reg),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			key := fmt.Sprintf("g%d:key", g)
			for i := 0; i < 300; i++ {
				switch i % 5 {
				case 0:
					l.SetRate(1 + float64(g))
				case 1:
					l.SetBurst(1 + g%10)
				case 2:
					l.SetRules(reg)
				case 3:
					l.SetRules(nil)
				case 4:
					l.SetRules(reg)
				}
				l.Allow(ctx(), key)
				l.Allow(ctx(), "vip:"+key)
				l.Reset(ctx(), key)
			}
		}(g)
	}
	wg.Wait()

	// Registry must remain intact and functional.
	rule, ok := reg.Lookup("vip:anything")
	if !ok || rule.Burst != 100 {
		t.Fatalf("registry corrupted: %+v ok=%v", rule, ok)
	}
}
