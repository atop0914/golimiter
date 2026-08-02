// Command basic demonstrates the simplest usage of golimiter:
// a token bucket limiter with the default in-memory store.
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/atop0914/golimiter"
)

func main() {
	// 10 requests/second sustained, burst up to 20.
	limiter, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(10, 20)),
	)
	if err != nil {
		panic(err)
	}
	defer limiter.Close()

	ctx := context.Background()

	// Fire 25 requests back-to-back. The first 20 (burst) succeed,
	// the remaining 5 are rate-limited.
	for i := 1; i <= 25; i++ {
		result, err := limiter.Allow(ctx, "user-123")
		if err != nil {
			panic(err)
		}
		status := "allowed"
		if !result.Allowed {
			status = "denied"
		}
		fmt.Printf("req %2d: %s (remaining=%d, retry-after=%v)\n",
			i, status, result.Remaining, result.RetryAfter)
	}

	// Reset the key to restore the full burst.
	if err := limiter.Reset(ctx, "user-123"); err != nil {
		panic(err)
	}
	result, _ := limiter.Allow(ctx, "user-123")
	fmt.Printf("after reset: allowed=%v remaining=%d\n", result.Allowed, result.Remaining)

	// Give the refill a moment to run, then confirm it refills over time.
	time.Sleep(2 * time.Second)
	result, _ = limiter.Allow(ctx, "user-123")
	fmt.Printf("after 2s: remaining=%d\n", result.Remaining)
}
