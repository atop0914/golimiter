// Command algorithms shows all five rate limiting algorithms behind
// a single uniform interface: TokenBucket, SlidingWindowLog,
// SlidingWindowCounter, LeakyBucket and GCRA.
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/atop0914/golimiter"
)

func run(name string, algo golimiter.Algorithm) {
	ctx := context.Background()
	limiter, err := golimiter.New(
		golimiter.WithAlgorithm(algo),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		panic(err)
	}
	defer limiter.Close()

	fmt.Printf("== %s ==\n", name)
	allowed := 0
	for i := 0; i < 8; i++ {
		r, err := limiter.Allow(ctx, "key-1")
		if err != nil {
			panic(err)
		}
		if r.Allowed {
			allowed++
		}
	}
	fmt.Printf("8 rapid requests: %d allowed, %d denied\n", allowed, 8-allowed)

	// Let the algorithm recover.
	time.Sleep(1100 * time.Millisecond)
	r, _ := limiter.Allow(ctx, "key-1")
	fmt.Printf("after 1.1s recovery: allowed=%v remaining=%d\n\n", r.Allowed, r.Remaining)
}

func main() {
	// All configs: 4 requests per second with a burst of 3.
	run("TokenBucket",
		golimiter.NewTokenBucket(4, 3))
	run("SlidingWindowLog",
		golimiter.NewSlidingWindowLog(4, time.Second))
	run("SlidingWindowCounter",
		golimiter.NewSlidingWindowCounter(4, time.Second))
	run("LeakyBucket",
		golimiter.NewLeakyBucket(4, 3))
	run("GCRA",
		golimiter.NewGCRA(4, 3))
}
