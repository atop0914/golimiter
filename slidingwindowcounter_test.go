package golimiter

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestSlidingWindowCounter_Basic(t *testing.T) {
	sw := NewSlidingWindowCounter(3, time.Second)
	ctx := context.Background()

	t.Run("first requests allowed", func(t *testing.T) {
		for i := 0; i < 3; i++ {
			result, err := sw.Allow(ctx, "key", nil)
			if err != nil {
				t.Fatalf("request %d: unexpected error: %v", i, err)
			}
			if !result.Allowed {
				t.Errorf("request %d should be allowed", i)
			}
		}
	})

	t.Run("exceeding limit denied", func(t *testing.T) {
		result, err := sw.Allow(ctx, "key", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.Allowed {
			t.Error("4th request should be denied")
		}
		if result.RetryAfter <= 0 {
			t.Error("RetryAfter should be positive")
		}
	})

	t.Run("window resets after full window", func(t *testing.T) {
		// Wait for a full window to pass so the counter resets.
		time.Sleep(1100 * time.Millisecond)

		result, err := sw.Allow(ctx, "key", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !result.Allowed {
			t.Error("request should be allowed after window resets")
		}
	})
}

func TestSlidingWindowCounter_DifferentKeys(t *testing.T) {
	sw := NewSlidingWindowCounter(1, time.Second)
	ctx := context.Background()

	r1, _ := sw.Allow(ctx, "key-1", nil)
	r2, _ := sw.Allow(ctx, "key-2", nil)

	if !r1.Allowed || !r2.Allowed {
		t.Error("different keys should be independent")
	}

	r3, _ := sw.Allow(ctx, "key-1", nil)
	if r3.Allowed {
		t.Error("same key should be rate limited")
	}
}

func TestSlidingWindowCounter_Reset(t *testing.T) {
	sw := NewSlidingWindowCounter(1, time.Second)
	ctx := context.Background()

	sw.Allow(ctx, "key", nil)

	result, _ := sw.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("second request should be denied")
	}

	err := sw.Reset(ctx, "key", nil)
	if err != nil {
		t.Fatalf("reset error: %v", err)
	}

	result, _ = sw.Allow(ctx, "key", nil)
	if !result.Allowed {
		t.Error("should be allowed after reset")
	}
}

func TestSlidingWindowCounter_Concurrent(t *testing.T) {
	sw := NewSlidingWindowCounter(100, time.Second)
	ctx := context.Background()

	var wg sync.WaitGroup
	allowed := make(chan bool, 200)

	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, _ := sw.Allow(ctx, "concurrent-key", nil)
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

	// With maxReqs=100, approximately 100 should be allowed.
	// The counter algorithm is coarser than log, so we use a wider tolerance.
	if trueCount > 120 {
		t.Errorf("allowed %d requests, expected <= 120", trueCount)
	}
	if trueCount < 80 {
		t.Errorf("allowed %d requests, expected >= 80", trueCount)
	}
}

func TestSlidingWindowCounter_ResultFields(t *testing.T) {
	sw := NewSlidingWindowCounter(5, time.Second)
	ctx := context.Background()

	result, _ := sw.Allow(ctx, "key", nil)

	if result.Limit != 5 {
		t.Errorf("limit = %d, want 5", result.Limit)
	}
	if result.Remaining > 4 || result.Remaining < 0 {
		t.Errorf("remaining = %d, out of expected range [0,4]", result.Remaining)
	}
	if result.Reset.IsZero() {
		t.Error("reset time should not be zero")
	}
}

func TestSlidingWindowCounter_WindowSizeConfig(t *testing.T) {
	sw := NewSlidingWindowCounter(10, 500*time.Millisecond)
	ctx := context.Background()

	for i := 0; i < 10; i++ {
		result, _ := sw.Allow(ctx, "key", nil)
		if !result.Allowed {
			t.Fatalf("request %d should be allowed", i)
		}
	}

	result, _ := sw.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("11th request should be denied")
	}
}

func TestSlidingWindowCounter_Approximation(t *testing.T) {
	// SWC is an approximation; this test verifies it allows roughly
	// the correct number of requests over a sliding window transition.
	sw := NewSlidingWindowCounter(10, 500*time.Millisecond)
	ctx := context.Background()

	// Fire 10 requests quickly (all within the first window).
	for i := 0; i < 10; i++ {
		result, _ := sw.Allow(ctx, "approx-key", nil)
		if !result.Allowed {
			t.Fatalf("request %d should be allowed", i)
		}
	}

	// Wait past the current window boundary into a new one.
	time.Sleep(600 * time.Millisecond)

	// Now we're in a new window. prevCount=10, currCount=0.
	// weight ≈ 100ms/500ms ≈ 0.2, so estimated = 10*0.8 = 8.0
	// We should be able to send about 2 more requests (10 - 8 = 2).

	// Also verify that we can still send some requests despite
	// the previous window having a full 10 count.
	allowed := 0
	for i := 0; i < 5; i++ {
		result, _ := sw.Allow(ctx, "approx-key", nil)
		if result.Allowed {
			allowed++
		}
	}
	t.Logf("After window transition, got %d additional allowed out of 5", allowed)
	if allowed < 1 {
		t.Error("should allow at least 1 request after window transition")
	}
}

func TestSlidingWindowCounter_EdgeCases(t *testing.T) {
	t.Run("high rate small window", func(t *testing.T) {
		sw := NewSlidingWindowCounter(1000, 100*time.Millisecond)
		ctx := context.Background()

		for i := 0; i < 1000; i++ {
			sw.Allow(ctx, "key", nil)
		}
	})

	t.Run("zero max requests", func(t *testing.T) {
		sw := NewSlidingWindowCounter(0, time.Second)
		ctx := context.Background()

		result, _ := sw.Allow(ctx, "key", nil)
		if result.Allowed {
			t.Error("request should be denied with maxReqs=0")
		}
	})

	t.Run("large window", func(t *testing.T) {
		sw := NewSlidingWindowCounter(100, 24*time.Hour)
		ctx := context.Background()

		for i := 0; i < 100; i++ {
			result, _ := sw.Allow(ctx, "key", nil)
			if !result.Allowed {
				t.Fatalf("request %d should be allowed within capacity", i)
			}
		}

		result, _ := sw.Allow(ctx, "key", nil)
		if result.Allowed {
			t.Error("request should be denied after capacity")
		}
	})

	t.Run("custom small window", func(t *testing.T) {
		sw := NewSlidingWindowCounter(5, 50*time.Millisecond)
		ctx := context.Background()

		for i := 0; i < 5; i++ {
			result, _ := sw.Allow(ctx, "key", nil)
			if !result.Allowed {
				t.Fatalf("request %d should be allowed", i)
			}
		}

		result, _ := sw.Allow(ctx, "key", nil)
		if result.Allowed {
			t.Error("should be denied after exceeding limit")
		}
	})
}

func TestSlidingWindowCounter_RemainingDecreases(t *testing.T) {
	sw := NewSlidingWindowCounter(5, time.Second)
	ctx := context.Background()

	// With SWC, remaining is an estimate, but should generally decrease.
	prevRemaining := int64(5)
	for i := 0; i < 5; i++ {
		result, _ := sw.Allow(ctx, "key", nil)
		if !result.Allowed {
			t.Fatalf("request %d should be allowed", i)
		}
		if result.Remaining >= prevRemaining && i > 0 {
			// Remaining should trend downward (but may plateau briefly).
			t.Logf("request %d: remaining=%d, prev=%d (may not always decrease for SWC)",
				i, result.Remaining, prevRemaining)
		}
		prevRemaining = result.Remaining
	}

	result, _ := sw.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("excess request should be denied")
	}
}

func TestSlidingWindowCounter_WithLimiter(t *testing.T) {
	l, err := New(
		WithAlgorithm(NewSlidingWindowCounter(5, time.Second)),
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
		t.Error("6th request should be denied")
	}
}

func TestSlidingWindowCounter_KeyOverride(t *testing.T) {
	l, err := New(
		WithAlgorithm(NewSlidingWindowCounter(1, time.Second)),
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer l.Close()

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

func TestSlidingWindowCounter_WindowTransition(t *testing.T) {
	// Test that transitioning from one fixed window to the next works.
	// SWC is an approximation — during the transition window, the estimated
	// count from the previous window reduces available capacity.
	sw := NewSlidingWindowCounter(5, 50*time.Millisecond)
	ctx := context.Background()

	// Fill the current window.
	for i := 0; i < 5; i++ {
		result, _ := sw.Allow(ctx, "key", nil)
		if !result.Allowed {
			t.Fatalf("request %d should be allowed", i)
		}
	}

	result, _ := sw.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Fatal("should be denied after filling")
	}

	// Wait for a full window to pass so it transitions to a new window.
	time.Sleep(60 * time.Millisecond)

	// Now we're in a new window. prevCount=5, currCount=0.
	// weight ≈ 10ms/50ms ≈ 0.2, so estimated = 5*0.8 + 0 = 4.0
	// First request: estimated=4.0 < 5 → ALLOW, currCount=1
	// Second request: estimated=5*0.8+1 = 5.0 >= 5 → DENY
	// So we get exactly 1 request during the transition (expected).
	allowed := 0
	for i := 0; i < 5; i++ {
		result, _ := sw.Allow(ctx, "key", nil)
		if result.Allowed {
			allowed++
		}
	}
	// Due to the approximation, we should still get at least 1 request.
	if allowed < 1 {
		t.Errorf("expected at least 1 allowed during window transition, got %d", allowed)
	}
	t.Logf("Window transition: allowed %d out of 5 requests (expected ~1-3 due to approximation)", allowed)
}

// ExampleSlidingWindowCounter demonstrates basic usage.
func ExampleSlidingWindowCounter() {
	sw := NewSlidingWindowCounter(10, time.Second)
	ctx := context.Background()

	result, _ := sw.Allow(ctx, "user-123", nil)
	fmt.Printf("Allowed: %v, Remaining: %d\n", result.Allowed, result.Remaining)
	// Output: Allowed: true, Remaining: 9
}
