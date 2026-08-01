package golimiter

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestGCRA_Basic(t *testing.T) {
	g := NewGCRA(10, 5) // 10 req/s, burst 5
	ctx := context.Background()

	// First 5 requests should be allowed (burst).
	for i := 0; i < 5; i++ {
		result, err := g.Allow(ctx, "key", nil)
		if err != nil {
			t.Fatalf("request %d: unexpected error: %v", i, err)
		}
		if !result.Allowed {
			t.Errorf("request %d should be allowed (burst=5)", i)
		}
	}

	// 6th immediate request should be denied.
	result, err := g.Allow(ctx, "key", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Allowed {
		t.Error("6th request should be denied (burst=5)")
	}
	if result.RetryAfter <= 0 {
		t.Error("RetryAfter should be positive")
	}
}

func TestGCRA_RateLimit(t *testing.T) {
	g := NewGCRA(10, 10) // 10 req/s, burst 10
	ctx := context.Background()

	// Drain the full burst.
	for i := 0; i < 10; i++ {
		result, _ := g.Allow(ctx, "key", nil)
		if !result.Allowed {
			t.Fatalf("request %d should be allowed (burst=10)", i)
		}
	}

	result, _ := g.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("11th immediate request should be denied")
	}

	// After ~110ms (one emission interval of 100ms), one slot frees up.
	time.Sleep(110 * time.Millisecond)
	result, _ = g.Allow(ctx, "key", nil)
	if !result.Allowed {
		t.Error("request should be allowed after waiting one emission interval")
	}
}

func TestGCRA_Burst(t *testing.T) {
	g := NewGCRA(10, 3) // 10 req/s, burst 3
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		result, _ := g.Allow(ctx, "burst-key", nil)
		if !result.Allowed {
			t.Fatalf("request %d should be allowed (burst=3)", i)
		}
	}

	result, _ := g.Allow(ctx, "burst-key", nil)
	if result.Allowed {
		t.Error("4th request should be denied (burst=3)")
	}
}

func TestGCRA_RecoveryAfterWait(t *testing.T) {
	g := NewGCRA(10, 1) // 1 request per 100ms, burst 1
	ctx := context.Background()

	result, _ := g.Allow(ctx, "key", nil)
	if !result.Allowed {
		t.Fatal("first request should be allowed")
	}

	result, _ = g.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("second immediate request should be denied (burst=1)")
	}

	time.Sleep(110 * time.Millisecond)
	result, _ = g.Allow(ctx, "key", nil)
	if !result.Allowed {
		t.Error("request should be allowed after one emission interval")
	}
}

func TestGCRA_BurstReplenishment(t *testing.T) {
	g := NewGCRA(10, 5) // 10 req/s, burst 5
	ctx := context.Background()

	// Drain the burst.
	for i := 0; i < 5; i++ {
		g.Allow(ctx, "key", nil)
	}
	result, _ := g.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Fatal("6th immediate request should be denied")
	}

	// Wait 200ms: exactly 2 slots free up (2 * 100ms emission interval).
	time.Sleep(200 * time.Millisecond)

	for i := 0; i < 2; i++ {
		result, _ := g.Allow(ctx, "key", nil)
		if !result.Allowed {
			t.Errorf("request %d should be allowed after wait", i)
		}
	}
	result, _ = g.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("third request should be denied (only 2 slots freed)")
	}
}

func TestGCRA_SustainedRate(t *testing.T) {
	g := NewGCRA(50, 50) // 50 req/s sustained, burst 50
	ctx := context.Background()

	// Drain the burst allowance.
	for i := 0; i < 50; i++ {
		g.Allow(ctx, "key", nil)
	}

	// Send requests at the sustained rate (one per 20ms).
	allowed := 0
	for i := 0; i < 25; i++ {
		time.Sleep(20 * time.Millisecond)
		result, _ := g.Allow(ctx, "key", nil)
		if result.Allowed {
			allowed++
		}
	}

	t.Logf("Allowed %d of 25 requests at sustained rate", allowed)
	// Time.Sleep never returns early, so requests arrive at-or-after
	// their slot; only heavy scheduling jitter could deny some.
	if allowed < 20 {
		t.Errorf("expected ~25 allowed at sustained rate, got %d", allowed)
	}
}

func TestGCRA_DifferentKeys(t *testing.T) {
	g := NewGCRA(10, 1)
	ctx := context.Background()

	r1, _ := g.Allow(ctx, "key-1", nil)
	r2, _ := g.Allow(ctx, "key-2", nil)

	if !r1.Allowed || !r2.Allowed {
		t.Error("different keys should be independent")
	}

	r3, _ := g.Allow(ctx, "key-1", nil)
	if r3.Allowed {
		t.Error("same key should be rate limited (burst=1)")
	}
}

func TestGCRA_Reset(t *testing.T) {
	g := NewGCRA(10, 1)
	ctx := context.Background()

	g.Allow(ctx, "key", nil)

	result, _ := g.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("second request should be denied")
	}

	err := g.Reset(ctx, "key", nil)
	if err != nil {
		t.Fatalf("reset error: %v", err)
	}

	result, _ = g.Allow(ctx, "key", nil)
	if !result.Allowed {
		t.Error("should be allowed after reset")
	}
}

func TestGCRA_Concurrent(t *testing.T) {
	g := NewGCRA(1000, 100)
	ctx := context.Background()

	var wg sync.WaitGroup
	allowed := make(chan bool, 200)

	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, _ := g.Allow(ctx, "concurrent-key", nil)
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

	// With burst=100, at most ~100 should be allowed in a tight loop.
	if trueCount > 120 {
		t.Errorf("allowed %d requests, expected <= 120", trueCount)
	}
	if trueCount < 80 {
		t.Errorf("allowed %d requests, expected >= 80", trueCount)
	}
}

func TestGCRA_ResultFields(t *testing.T) {
	g := NewGCRA(10, 5)
	ctx := context.Background()

	result, _ := g.Allow(ctx, "key", nil)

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

func TestGCRA_RemainingDecreases(t *testing.T) {
	g := NewGCRA(10, 5)
	ctx := context.Background()

	prev := int64(5)
	for i := 0; i < 5; i++ {
		result, _ := g.Allow(ctx, "key", nil)
		if !result.Allowed {
			t.Fatalf("request %d should be allowed", i)
		}
		if result.Remaining >= prev {
			t.Errorf("remaining should decrease: got %d, prev %d", result.Remaining, prev)
		}
		prev = result.Remaining
	}
}

func TestGCRA_ZeroRate(t *testing.T) {
	g := NewGCRA(0, 5)
	ctx := context.Background()

	result, err := g.Allow(ctx, "key", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Allowed {
		t.Error("rate=0 should deny all requests")
	}
	if result.Limit != 0 {
		t.Errorf("limit should be 0, got %d", result.Limit)
	}
}

func TestGCRA_ZeroBurst(t *testing.T) {
	g := NewGCRA(10, 0) // burst 0 is treated as 1
	ctx := context.Background()

	result, _ := g.Allow(ctx, "key", nil)
	if !result.Allowed {
		t.Error("first request should be allowed")
	}
	if result.Limit != 1 {
		t.Errorf("limit should be 1 (burst 0 normalized), got %d", result.Limit)
	}

	result, _ = g.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("second immediate request should be denied (burst=1)")
	}
}

func TestGCRA_WithLimiter(t *testing.T) {
	l, err := New(
		WithAlgorithm(NewGCRA(10, 3)),
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer l.Close()

	ctx := context.Background()

	for i := 0; i < 3; i++ {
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
		t.Error("4th request should be denied (burst=3)")
	}
}

func TestGCRA_KeyOverride(t *testing.T) {
	l, _ := New(
		WithAlgorithm(NewGCRA(10, 1)),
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

// ExampleGCRA demonstrates basic usage.
func ExampleGCRA() {
	g := NewGCRA(10, 5)
	ctx := context.Background()

	result, _ := g.Allow(ctx, "user-123", nil)
	fmt.Printf("Allowed: %v, Remaining: %d\n", result.Allowed, result.Remaining)
	// Output: Allowed: true, Remaining: 4
}
