package golimiter

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

// slowRate used for tests that must not leak during execution.
// At rate ~1e-12 req/s, typical test overhead (~100-300μs) leaks
// ~1e-16 to 3e-16 requests — well below float64 ULP for the values
// we work with (~1e-15), so the subtraction always rounds to 0.
const slowRate = 1e-12

func TestLeakyBucket_Basic(t *testing.T) {
	// Use a very slow leak rate so the time between assertions
	// doesn't cause unintentional leak.
	lb := NewLeakyBucket(slowRate, 5)
	ctx := context.Background()

	// Fill the bucket all 5 slots.
	for i := 0; i < 5; i++ {
		result, err := lb.Allow(ctx, "key", nil)
		if err != nil {
			t.Fatalf("request %d: unexpected error: %v", i, err)
		}
		if !result.Allowed {
			t.Errorf("request %d should be allowed (capacity=5)", i)
		}
	}

	// 6th request should be denied — bucket is full.
	result, err := lb.Allow(ctx, "key", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Allowed {
		t.Error("6th request should be denied (capacity=5)")
	}
	if result.RetryAfter <= 0 {
		t.Error("RetryAfter should be positive")
	}
}

func TestLeakyBucket_BucketLeaks(t *testing.T) {
	lb := NewLeakyBucket(10, 5) // meaningful rate: 10 req/s
	ctx := context.Background()

	// Fill the bucket.
	for i := 0; i < 5; i++ {
		lb.Allow(ctx, "key", nil)
	}

	// Wait for ~200ms. At 10 req/s, ~2 requests should leak.
	time.Sleep(200 * time.Millisecond)

	result, err := lb.Allow(ctx, "key", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.Allowed {
		t.Error("request should be allowed after bucket leaks")
	}
}

func TestLeakyBucket_DifferentKeys(t *testing.T) {
	lb := NewLeakyBucket(slowRate, 1)
	ctx := context.Background()

	r1, _ := lb.Allow(ctx, "key-1", nil)
	r2, _ := lb.Allow(ctx, "key-2", nil)

	if !r1.Allowed || !r2.Allowed {
		t.Error("different keys should be independent")
	}

	r3, _ := lb.Allow(ctx, "key-1", nil)
	if r3.Allowed {
		t.Error("same key should be rate limited (capacity=1)")
	}
}

func TestLeakyBucket_Reset(t *testing.T) {
	lb := NewLeakyBucket(slowRate, 1)
	ctx := context.Background()

	lb.Allow(ctx, "key", nil)

	result, _ := lb.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("second request should be denied")
	}

	err := lb.Reset(ctx, "key", nil)
	if err != nil {
		t.Fatalf("reset error: %v", err)
	}

	result, _ = lb.Allow(ctx, "key", nil)
	if !result.Allowed {
		t.Error("should be allowed after reset")
	}
}

func TestLeakyBucket_Concurrent(t *testing.T) {
	lb := NewLeakyBucket(1000, 100)
	ctx := context.Background()

	var wg sync.WaitGroup
	allowed := make(chan bool, 200)

	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, _ := lb.Allow(ctx, "concurrent-key", nil)
			allowed <- result.Allowed
		}()
	}

	wg.Wait()
	close(allowed)

	trueCount := 0
	for a := range allowed {
		if a {
			trueCount++
		}
	}

	// With capacity=100, at most ~100 should be allowed in a tight loop.
	if trueCount > 120 {
		t.Errorf("allowed %d requests, expected <= 120", trueCount)
	}
	if trueCount < 80 {
		t.Errorf("allowed %d requests, expected >= 80", trueCount)
	}
}

func TestLeakyBucket_ResultFields(t *testing.T) {
	lb := NewLeakyBucket(10, 5)
	ctx := context.Background()

	result, _ := lb.Allow(ctx, "key", nil)

	if result.Limit != 5 {
		t.Errorf("limit = %d, want 5", result.Limit)
	}
	if result.Remaining < 0 || result.Remaining > 5 {
		t.Errorf("remaining out of range: %d", result.Remaining)
	}
	if result.Reset.IsZero() {
		t.Error("reset time should not be zero")
	}
}

func TestLeakyBucket_ZeroCapacity(t *testing.T) {
	lb := NewLeakyBucket(10, 0)
	ctx := context.Background()

	// capacity=0: first request allowed, subsequent denied immediately.
	result, err := lb.Allow(ctx, "key", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.Allowed {
		t.Error("first request should be allowed even with capacity=0")
	}

	result, _ = lb.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("second request should be denied with capacity=0")
	}

	if result.Limit != 0 {
		t.Errorf("limit should be 0, got %d", result.Limit)
	}
}

func TestLeakyBucket_SlowRate(t *testing.T) {
	lb := NewLeakyBucket(slowRate, 1) // 1 request per 10000s
	ctx := context.Background()

	result, _ := lb.Allow(ctx, "key", nil)
	if !result.Allowed {
		t.Error("first request should be allowed")
	}

	// Second request immediately: should be denied (no meaningful leak).
	result, _ = lb.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("second request should be denied (very slow rate)")
	}

	if result.RetryAfter <= 0 {
		t.Error("RetryAfter should be positive for slow rate")
	}
}

func TestLeakyBucket_LeakRate(t *testing.T) {
	lb := NewLeakyBucket(100, 100) // 100 req/s, capacity=100
	ctx := context.Background()

	// Fill bucket completely.
	for i := 0; i < 100; i++ {
		lb.Allow(ctx, "key", nil)
	}

	// After 500ms, approximately 50 requests should have leaked (rate=100/s).
	time.Sleep(500 * time.Millisecond)

	// Should be able to allow ~50 more requests.
	allowed := 0
	for i := 0; i < 100; i++ {
		result, _ := lb.Allow(ctx, "key", nil)
		if result.Allowed {
			allowed++
		}
	}

	t.Logf("After 500ms leak, allowed %d out of 100 requests", allowed)
	if allowed < 30 || allowed > 70 {
		t.Errorf("expected ~50 allowed, got %d", allowed)
	}
}

func TestLeakyBucket_ImmediateRetryAfter(t *testing.T) {
	lb := NewLeakyBucket(slowRate, 1)
	ctx := context.Background()

	lb.Allow(ctx, "key", nil) // fill bucket

	result, _ := lb.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Fatal("second request should be denied")
	}
	if result.RetryAfter <= 0 {
		t.Error("RetryAfter should be positive")
	}
}

func TestLeakyBucket_WithLimiter(t *testing.T) {
	l, err := New(
		WithAlgorithm(NewLeakyBucket(slowRate, 5)),
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer l.Close()

	ctx := context.Background()

	for i := 0; i < 5; i++ {
		result, err := l.Allow(ctx)
		if err != nil {
			t.Fatalf("request %d: unexpected error: %v", i, err)
		}
		if !result.Allowed {
			t.Errorf("request %d should be allowed", i)
		}
	}

	result, err := l.Allow(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Allowed {
		t.Error("6th request should be denied (capacity=5)")
	}
}

func TestLeakyBucket_KeyOverride(t *testing.T) {
	l, _ := New(
		WithAlgorithm(NewLeakyBucket(slowRate, 1)),
	)

	ctx := context.Background()

	result, _ := l.Allow(ctx, "key-a")
	if !result.Allowed {
		t.Error("first request for key-a should be allowed")
	}

	result, _ = l.Allow(ctx, "key-a")
	if result.Allowed {
		t.Error("second immediate request for key-a should be denied")
	}

	result, _ = l.Allow(ctx, "key-b")
	if !result.Allowed {
		t.Error("first request for key-b should be allowed")
	}
}

func TestLeakyBucket_HighRateLargeCapacity(t *testing.T) {
	lb := NewLeakyBucket(slowRate, 1000)
	ctx := context.Background()

	for i := 0; i < 1000; i++ {
		result, _ := lb.Allow(ctx, "key", nil)
		if !result.Allowed {
			t.Fatalf("request %d should be allowed within capacity", i)
		}
	}

	result, _ := lb.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("request should be denied after capacity exceeded")
	}
}

// ExampleLeakyBucket demonstrates basic usage.
func ExampleLeakyBucket() {
	lb := NewLeakyBucket(10, 5)
	ctx := context.Background()

	result, _ := lb.Allow(ctx, "user-123", nil)
	fmt.Printf("Allowed: %v, Remaining: %d\n", result.Allowed, result.Remaining)
	// Output: Allowed: true, Remaining: 4
}
