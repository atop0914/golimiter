// Command dynamic-config demonstrates GoLimiter's dynamic configuration:
// hot-reloading the global rate/burst at runtime with SetRate/SetBurst and
// per-key quotas via a RuleRegistry, including rule TTL expiry.
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/atop0914/golimiter"
)

func main() {
	// Start with a conservative global limit: 5 req/s, burst 5.
	limiter, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(5, 5)),
		golimiter.WithStore(golimiter.NewMemoryStore()),
	)
	if err != nil {
		panic(err)
	}
	defer limiter.Close()

	ctx := context.Background()

	// Give VIP users their own quota: 100 req/s, burst 200.
	// TTL 0 means the rule never expires.
	rules := golimiter.NewRuleRegistry()
	if err := rules.Set(golimiter.Rule{
		Pattern: "vip:*",
		Rate:    100,
		Burst:   200,
	}); err != nil {
		panic(err)
	}

	// Promo users get a temporary 50 req/s boost that expires after 2s.
	if err := rules.Set(golimiter.Rule{
		Pattern: "promo:*",
		Rate:    50,
		Burst:   50,
		TTL:     2 * time.Second,
	}); err != nil {
		panic(err)
	}

	if err := limiter.SetRules(rules); err != nil {
		panic(err)
	}

	fmt.Println("== per-key rules (RuleRegistry) ==")
	for _, key := range []string{"user:1", "vip:42", "promo:7"} {
		r, _ := limiter.Allow(ctx, key)
		fmt.Printf("%-8s allowed=%v remaining=%d limit=%d\n",
			key, r.Allowed, r.Remaining, r.Limit)
	}

	fmt.Println("\n== hot reload (SetRate/SetBurst) ==")
	fmt.Printf("rule count: %d (vip + promo rules alive)\n", rules.Len())

	// A traffic surge hits: raise the global limit 10x. The change is
	// atomic and takes effect immediately — no rebuild. Reset the key so
	// the next request starts from the new, larger burst.
	if err := limiter.SetRate(50); err != nil {
		panic(err)
	}
	if err := limiter.SetBurst(100); err != nil {
		panic(err)
	}
	if err := limiter.Reset(ctx, "user:1"); err != nil {
		panic(err)
	}

	// The first 100 requests now pass (new burst capacity).
	allowed := 0
	for i := 0; i < 100; i++ {
		r, _ := limiter.Allow(ctx, "user:1")
		if r.Allowed {
			allowed++
		}
	}
	fmt.Printf("after SetRate(50)/SetBurst(100): %d/100 allowed\n", allowed)

	// Invalid updates are rejected and leave the config untouched.
	if err := limiter.SetRate(0); err != nil {
		fmt.Printf("SetRate(0) rejected as expected: %v\n", err)
	}

	// Wait for the promo rule to expire, then verify it is gone.
	// Rules expire lazily on lookup; Cleanup() purges them eagerly.
	fmt.Println("\n== rule TTL expiry ==")
	fmt.Printf("before wait:  promo rule present=%v\n", rulePresent(rules, "promo:7"))
	time.Sleep(2500 * time.Millisecond)
	removed := rules.Cleanup()
	fmt.Printf("after 2.5s:   Cleanup() removed %d expired rule(s)\n", removed)
	fmt.Printf("after wait:   promo rule present=%v\n", rulePresent(rules, "promo:7"))
	fmt.Printf("rule count:   %d (only the permanent vip rule remains)\n", rules.Len())

	// Without the promo rule, promo users fall back to the global limit.
	r, _ := limiter.Allow(ctx, "promo:7")
	fmt.Printf("promo:7 after expiry: allowed=%v remaining=%d limit=%d\n",
		r.Allowed, r.Remaining, r.Limit)
}

// rulePresent reports whether a rule currently applies to key.
func rulePresent(rules *golimiter.RuleRegistry, key string) bool {
	_, ok := rules.Lookup(key)
	return ok
}
