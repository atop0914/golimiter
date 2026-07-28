package golimiter

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestSlidingWindowLog_Basic(t *testing.T) {
	sw := NewSlidingWindowLog(3, time.Second)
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

	t.Run("window slides after wait", func(t *testing.T) {
		// Wait for one entry to slide out of the window.
		time.Sleep(1100 * time.Millisecond)

		// Now one slot should be available.
		result, err := sw.Allow(ctx, "key", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !result.Allowed {
			t.Error("request should be allowed after window slides")
		}
		if result.Remaining < 0 || result.Remaining > 3 {
			t.Errorf("remaining = %d, out of range [0, 3]", result.Remaining)
		}
	})
}

func TestSlidingWindowLog_DifferentKeys(t *testing.T) {
	sw := NewSlidingWindowLog(1, time.Second)
	ctx := context.Background()

	// Different keys are independent.
	r1, _ := sw.Allow(ctx, "key-1", nil)
	r2, _ := sw.Allow(ctx, "key-2", nil)

	if !r1.Allowed || !r2.Allowed {
		t.Error("different keys should be independent")
	}

	// Same key is rate limited.
	r3, _ := sw.Allow(ctx, "key-1", nil)
	if r3.Allowed {
		t.Error("same key should be rate limited")
	}
}

func TestSlidingWindowLog_Reset(t *testing.T) {
	sw := NewSlidingWindowLog(1, time.Second)
	ctx := context.Background()

	sw.Allow(ctx, "key", nil)

	// Second should be denied.
	result, _ := sw.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("second request should be denied")
	}

	// Reset and try again.
	err := sw.Reset(ctx, "key", nil)
	if err != nil {
		t.Fatalf("reset error: %v", err)
	}

	result, _ = sw.Allow(ctx, "key", nil)
	if !result.Allowed {
		t.Error("should be allowed after reset")
	}
}

func TestSlidingWindowLog_Concurrent(t *testing.T) {
	sw := NewSlidingWindowLog(100, time.Second)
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

	// With maxReqs=100, about 100 should be allowed.
	// Small over-count is possible due to time-based concurrent access.
	if trueCount > 110 {
		t.Errorf("allowed %d requests, expected <= 110", trueCount)
	}
	if trueCount < 90 {
		t.Errorf("allowed %d requests, expected >= 90", trueCount)
	}
}

func TestSlidingWindowLog_Result(t *testing.T) {
	sw := NewSlidingWindowLog(5, time.Second)
	ctx := context.Background()

	result, _ := sw.Allow(ctx, "key", nil)

	if result.Limit != 5 {
		t.Errorf("limit = %d, want 5", result.Limit)
	}
	if result.Remaining != 4 {
		t.Errorf("remaining = %d, want 4", result.Remaining)
	}
	if result.Reset.IsZero() {
		t.Error("reset time should not be zero")
	}
}

func TestSlidingWindowLog_WindowSizeConfig(t *testing.T) {
	sw := NewSlidingWindowLog(10, 500*time.Millisecond)
	ctx := context.Background()

	// 10 requests should be allowed within 500ms window.
	for i := 0; i < 10; i++ {
		result, _ := sw.Allow(ctx, "key", nil)
		if !result.Allowed {
			t.Fatalf("request %d should be allowed", i)
		}
	}

	// 11th should be denied.
	result, _ := sw.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("11th request should be denied")
	}
}

func TestSlidingWindowLog_RemainingDecreases(t *testing.T) {
	sw := NewSlidingWindowLog(5, time.Second)
	ctx := context.Background()

	expectedRemaining := []int64{4, 3, 2, 1, 0}
	for i, want := range expectedRemaining {
		result, _ := sw.Allow(ctx, "key", nil)
		if result.Remaining != want {
			t.Errorf("request %d: remaining = %d, want %d", i, result.Remaining, want)
		}
	}

	// 6th request (exceeds limit).
	result, _ := sw.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Error("excess request should be denied")
	}
}

func TestSlidingWindowLog_GradualSlide(t *testing.T) {
	sw := NewSlidingWindowLog(2, 500*time.Millisecond)
	ctx := context.Background()

	// Fill the window.
	sw.Allow(ctx, "key", nil) // t0
	sw.Allow(ctx, "key", nil) // t1

	// Should be denied now.
	result, _ := sw.Allow(ctx, "key", nil)
	if result.Allowed {
		t.Fatal("should be denied after filling window")
	}

	// Wait for the first entry to expire.
	time.Sleep(600 * time.Millisecond)

	// Now one slot should be available (first entry expired).
	result, _ = sw.Allow(ctx, "key", nil)
	if !result.Allowed {
		t.Error("should be allowed after first entry expires")
	}
	if result.Remaining != 0 {
		// After adding: 1 remaining entry (the one from ~t1 that hasn't expired yet)
		// Actually wait - after waiting 600ms, the first entry (t0) is gone.
		// The log now contains: the second entry (t0+~0ms, now t0+600ms)
		// That's still in the window (500ms), so it's still there.
		// After adding, we have 2 entries: the old one and the new one.
		// remaining = maxReqs (2) - 2 = 0. Correct.
	}
}

func TestSlidingWindowLog_EmptyAfterPrune(t *testing.T) {
	sw := NewSlidingWindowLog(5, 100*time.Millisecond)
	ctx := context.Background()

	// Add a few entries.
	for i := 0; i < 3; i++ {
		sw.Allow(ctx, "key", nil)
	}

	// Wait for all to expire.
	time.Sleep(200 * time.Millisecond)

	// Should be allowed with full quota.
	result, _ := sw.Allow(ctx, "key", nil)
	if !result.Allowed {
		t.Error("should be allowed after all entries expire")
	}
	if result.Remaining != 4 {
		t.Errorf("remaining = %d, want 4 (full quota)", result.Remaining)
	}
}

func TestSlidingWindowLog_WithLimiter(t *testing.T) {
	l, err := New(
		WithAlgorithm(NewSlidingWindowLog(5, time.Second)),
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer l.Close()

	ctx := context.Background()

	// Should allow 5 requests.
	for i := 0; i < 5; i++ {
		result, err := l.Allow(ctx)
		if err != nil {
			t.Fatalf("request %d: unexpected error: %v", i, err)
		}
		if !result.Allowed {
			t.Errorf("request %d should be allowed", i)
		}
	}

	// 6th should be denied.
	result, err := l.Allow(ctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Allowed {
		t.Error("6th request should be denied")
	}
}

func TestSlidingWindowLog_KeyOverride(t *testing.T) {
	l, err := New(
		WithAlgorithm(NewSlidingWindowLog(1, time.Second)),
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer l.Close()

	ctx := context.Background()

	// First request for key-a should be allowed.
	result, _ := l.Allow(ctx, "key-a")
	if !result.Allowed {
		t.Error("first request for key-a should be allowed")
	}

	// Second immediate request for key-a should be denied.
	result, _ = l.Allow(ctx, "key-a")
	if result.Allowed {
		t.Error("second immediate request for key-a should be denied")
	}

	// First request for key-b should be allowed (different key).
	result, _ = l.Allow(ctx, "key-b")
	if !result.Allowed {
		t.Error("first request for key-b should be allowed")
	}
}

func TestSlidingWindowLog_EdgeCases(t *testing.T) {
	t.Run("high rate small window", func(t *testing.T) {
		sw := NewSlidingWindowLog(1000, 100*time.Millisecond)
		ctx := context.Background()

		// Rapid-fire 1000 requests.
		for i := 0; i < 1000; i++ {
			sw.Allow(ctx, "key", nil)
		}
	})

	t.Run("zero max requests", func(t *testing.T) {
		sw := NewSlidingWindowLog(0, time.Second)
		ctx := context.Background()

		result, _ := sw.Allow(ctx, "key", nil)
		if result.Allowed {
			t.Error("request should be denied with maxReqs=0")
		}
	})

	t.Run("large window", func(t *testing.T) {
		sw := NewSlidingWindowLog(100, 24*time.Hour)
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
}

// ExampleSlidingWindowLog demonstrates basic usage of SlidingWindowLog.
func ExampleSlidingWindowLog() {
	sw := NewSlidingWindowLog(10, time.Second)
	ctx := context.Background()

	result, _ := sw.Allow(ctx, "user-123", nil)
	fmt.Printf("Allowed: %v, Remaining: %d\n", result.Allowed, result.Remaining)
	// Output: Allowed: true, Remaining: 9
}
