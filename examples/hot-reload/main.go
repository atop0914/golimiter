// Command hot-reload simulates a running service whose rate limit quota is
// adjusted at runtime. It shows how Limit/Remaining in the Result reflect
// SetRate/SetBurst immediately — new capacity applies on the next state
// (a fresh key or after Reset) — without rebuilding the limiter.
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/atop0914/golimiter"
)

// check prints one Allow call against the current configuration.
func check(ctx context.Context, limiter *golimiter.Limiter, label string) {
	r, err := limiter.Allow(ctx, "service-a")
	if err != nil {
		panic(err)
	}
	status := "allowed"
	if !r.Allowed {
		status = "denied "
	}
	fmt.Printf("%-22s %s  limit=%-3d remaining=%-3d retry-after=%v\n",
		label, status, r.Limit, r.Remaining, r.RetryAfter)
}

// drain makes n consecutive Allow calls and reports how many passed.
func drain(ctx context.Context, limiter *golimiter.Limiter, n int) int {
	allowed := 0
	for i := 0; i < n; i++ {
		r, _ := limiter.Allow(ctx, "service-a")
		if r.Allowed {
			allowed++
		}
	}
	return allowed
}

func main() {
	ctx := context.Background()

	// Initial quota: 2 req/s with a burst of 3.
	limiter, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(2, 3)),
		golimiter.WithStore(golimiter.NewMemoryStore()),
	)
	if err != nil {
		panic(err)
	}
	defer limiter.Close()

	fmt.Println("== quota: 2 req/s, burst 3 ==")
	check(ctx, limiter, "req 1")
	check(ctx, limiter, "req 2")
	check(ctx, limiter, "req 3")
	check(ctx, limiter, "req 4 (denied)")

	// The service is under heavy load — ops raises the quota 25x.
	// SetRate/SetBurst are safe to call concurrently with Allow.
	fmt.Println("\n== ops raises quota: SetRate(50) SetBurst(75) ==")
	if err := limiter.SetRate(50); err != nil {
		panic(err)
	}
	if err := limiter.SetBurst(75); err != nil {
		panic(err)
	}

	// Raising the burst does NOT top up existing tokens: the bucket was
	// empty, so the very next request is still denied. Reset the key (or
	// wait for a new client) and the new capacity applies immediately.
	check(ctx, limiter, "next request")
	if err := limiter.Reset(ctx, "service-a"); err != nil {
		panic(err)
	}
	check(ctx, limiter, "after reset")

	// Drain the new burst: 75 requests should pass, the 76th is denied.
	n := drain(ctx, limiter, 76)
	fmt.Printf("drain 76 requests: %d allowed (burst=75)\n", n)

	// Traffic subsides — ops lowers the quota back down.
	fmt.Println("\n== ops lowers quota: SetRate(2) SetBurst(3) ==")
	if err := limiter.SetRate(2); err != nil {
		panic(err)
	}
	if err := limiter.SetBurst(3); err != nil {
		panic(err)
	}
	if err := limiter.Reset(ctx, "service-a"); err != nil {
		panic(err)
	}
	check(ctx, limiter, "after reset")
	check(ctx, limiter, "req 2")
	check(ctx, limiter, "req 3")
	check(ctx, limiter, "req 4 (denied)")

	// Wait for one refill tick, then confirm the lower sustained rate.
	time.Sleep(1100 * time.Millisecond)
	fmt.Println("\n== after 1.1s refill (2 req/s) ==")
	check(ctx, limiter, "refill tick")
	check(ctx, limiter, "refill tick 2")
}
