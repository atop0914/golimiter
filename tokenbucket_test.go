package golimiter

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestTokenBucket_Basic(t *testing.T) {
	tb := NewTokenBucket(10, 10)
	ctx := context.Background()

	t.Run("first request allowed", func(t *testing.T) {
		result, err := tb.Allow(ctx, "key", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !result.Allowed {
			t.Error("first request should be allowed")
		}
		if result.Limit != 10 {
			t.Errorf("limit = %d, want 10", result.Limit)
		}
	})

	t.Run("burst allows up to capacity", func(t *testing.T) {
		tb2 := NewTokenBucket(1, 5)
		for i := 0; i < 5; i++ {
			result, err := tb2.Allow(ctx, "burst-key", nil)
			if err != nil {
				t.Fatalf("request %d: unexpected error: %v", i, err)
			}
			if !result.Allowed {
				t.Errorf("request %d should be allowed", i)
			}
		}

		// 6th request should be denied.
		result, err := tb2.Allow(ctx, "burst-key", nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.Allowed {
			t.Error("6th request should be denied")
		}
		if result.RetryAfter <= 0 {
			t.Error("RetryAfter should be positive")
		}
	})

	t.Run("refill over time", func(t *testing.T) {
		tb3 := NewTokenBucket(100, 1) // 100/sec, burst=1
		ctx := context.Background()

		// Exhaust.
		tb3.Allow(ctx, "refill-key", nil)
		result, _ := tb3.Allow(ctx, "refill-key", nil)
		if result.Allowed {
			t.Error("should be denied after exhausting burst=1")
		}

		// Wait for refill.
		time.Sleep(15 * time.Millisecond) // ~1.5 tokens at 100/sec
		result, _ = tb3.Allow(ctx, "refill-key", nil)
		if !result.Allowed {
			t.Error("should be allowed after refill")
		}
	})
}

func TestTokenBucket_Keys(t *testing.T) {
	tb := NewTokenBucket(1, 1)
	ctx := context.Background()

	// Different keys are independent.
	r1, _ := tb.Allow(ctx, "key-1", nil)
	r2, _ := tb.Allow(ctx, "key-2", nil)

	if !r1.Allowed || !r2.Allowed {
		t.Error("different keys should be independent")
	}

	// Same key is rate limited.
	r3, _ := tb.Allow(ctx, "key-1", nil)
	if r3.Allowed {
		t.Error("same key should be rate limited")
	}
}

func TestTokenBucket_Reset(t *testing.T) {
	tb := NewTokenBucket(1, 1)
	ctx := context.Background()

	tb.Allow(ctx, "key", nil)
	tb.Allow(ctx, "key", nil) // denied

	err := tb.Reset(ctx, "key", nil)
	if err != nil {
		t.Fatalf("reset error: %v", err)
	}

	result, _ := tb.Allow(ctx, "key", nil)
	if !result.Allowed {
		t.Error("should be allowed after reset")
	}
}

func TestTokenBucket_Concurrent(t *testing.T) {
	tb := NewTokenBucket(1000, 1000)
	ctx := context.Background()

	var wg sync.WaitGroup
	allowed := make(chan bool, 2000)

	for i := 0; i < 2000; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, _ := tb.Allow(ctx, "concurrent-key", nil)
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

	// With burst=1000, approximately 1000 should be allowed.
	// Small over-count is possible due to time-based refill in concurrent scenarios.
	if trueCount > 1050 {
		t.Errorf("allowed %d requests, expected <= 1050", trueCount)
	}
	if trueCount < 900 {
		t.Errorf("allowed %d requests, expected >= 900", trueCount)
	}
}

func TestTokenBucket_Result(t *testing.T) {
	tb := NewTokenBucket(10, 20)
	ctx := context.Background()

	result, _ := tb.Allow(ctx, "key", nil)

	if result.Limit != 20 {
		t.Errorf("limit = %d, want 20", result.Limit)
	}
	if result.Remaining < 0 || result.Remaining > 20 {
		t.Errorf("remaining = %d, out of range [0, 20]", result.Remaining)
	}
	if result.Reset.IsZero() {
		t.Error("reset time should not be zero")
	}
}
