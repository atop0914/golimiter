// Command perkey demonstrates per-user rate limiting with a custom
// key extractor and rejection callbacks, the building blocks of an
// HTTP middleware.
package main

import (
	"context"
	"fmt"

	"github.com/atop0914/golimiter"
)

// userContextKey is a private type for the demo context key.
type userContextKey struct{}

// withUser embeds a user ID in the context.
func withUser(ctx context.Context, user string) context.Context {
	return context.WithValue(ctx, userContextKey{}, user)
}

// userExtractor pulls the user ID out of the context for rate limiting.
func userExtractor(ctx context.Context) string {
	if v, ok := ctx.Value(userContextKey{}).(string); ok {
		return v
	}
	return "anonymous"
}

func main() {
	limiter, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewGCRA(2, 2)), // 2 req/s per user
		golimiter.WithKeyExtractor(userExtractor),
		golimiter.WithOnRejected(func(ctx context.Context, key string, r *golimiter.Result) {
			fmt.Printf("  [callback] user %q rejected, retry after %v\n", key, r.RetryAfter)
		}),
	)
	if err != nil {
		panic(err)
	}
	defer limiter.Close()

	ctx := context.Background()

	// Two users share the limiter but are isolated by key.
	alice := withUser(ctx, "alice")
	bob := withUser(ctx, "bob")

	for i := 1; i <= 5; i++ {
		ra, _ := limiter.Allow(alice)
		rb, _ := limiter.Allow(bob)
		fmt.Printf("req %d: alice=%v bob=%v\n", i, ra.Allowed, rb.Allowed)
	}
}
