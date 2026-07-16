package golimiter

import (
	"context"
	"testing"
)

func TestNewLimiter(t *testing.T) {
	t.Run("nil algorithm returns error", func(t *testing.T) {
		_, err := New()
		if err != ErrInvalidConfig {
			t.Errorf("expected ErrInvalidConfig, got %v", err)
		}
	})

	t.Run("valid config creates limiter", func(t *testing.T) {
		l, err := New(
			WithAlgorithm(NewTokenBucket(10, 20)),
			WithStore(NewMemoryStore()),
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		defer l.Close()
	})

	t.Run("default store is memory", func(t *testing.T) {
		l, err := New(
			WithAlgorithm(NewTokenBucket(10, 20)),
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		defer l.Close()

		if _, ok := l.Store().(*MemoryStore); !ok {
			t.Error("expected default store to be MemoryStore")
		}
	})
}

func TestLimiter_Allow(t *testing.T) {
	t.Run("basic allow", func(t *testing.T) {
		l, _ := New(
			WithAlgorithm(NewTokenBucket(10, 10)),
		)
		defer l.Close()

		result, err := l.Allow(context.Background())
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !result.Allowed {
			t.Error("first request should be allowed")
		}
		if result.Remaining < 0 || result.Remaining > 10 {
			t.Errorf("remaining out of range: %d", result.Remaining)
		}
	})

	t.Run("key override", func(t *testing.T) {
		l, _ := New(
			WithAlgorithm(NewTokenBucket(1, 1)),
		)
		defer l.Close()

		// First request for key-a should be allowed.
		result, err := l.Allow(context.Background(), "key-a")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !result.Allowed {
			t.Error("first request for key-a should be allowed")
		}

		// Second immediate request for key-a should be denied.
		result, err = l.Allow(context.Background(), "key-a")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if result.Allowed {
			t.Error("second immediate request for key-a should be denied")
		}

		// First request for key-b should be allowed (different key).
		result, err = l.Allow(context.Background(), "key-b")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !result.Allowed {
			t.Error("first request for key-b should be allowed")
		}
	})

	t.Run("callbacks", func(t *testing.T) {
		var allowedCalled, rejectedCalled bool

		l, _ := New(
			WithAlgorithm(NewTokenBucket(1, 1)),
			WithOnAllowed(func(_ context.Context, _ string, _ *Result) {
				allowedCalled = true
			}),
			WithOnRejected(func(_ context.Context, _ string, _ *Result) {
				rejectedCalled = true
			}),
		)
		defer l.Close()

		l.Allow(context.Background())
		if !allowedCalled {
			t.Error("OnAllowed callback not called")
		}

		l.Allow(context.Background())
		if !rejectedCalled {
			t.Error("OnRejected callback not called")
		}
	})

	t.Run("empty key returns error", func(t *testing.T) {
		l, _ := New(
			WithAlgorithm(NewTokenBucket(10, 10)),
			WithKeyExtractor(func(_ context.Context) string { return "" }),
		)
		defer l.Close()

		_, err := l.Allow(context.Background())
		if err != ErrInvalidConfig {
			t.Errorf("expected ErrInvalidConfig, got %v", err)
		}
	})
}

func TestLimiter_Reset(t *testing.T) {
	l, _ := New(
		WithAlgorithm(NewTokenBucket(1, 1)),
	)
	defer l.Close()

	// Exhaust the bucket.
	l.Allow(context.Background(), "key")
	result, _ := l.Allow(context.Background(), "key")
	if result.Allowed {
		t.Error("should be rate limited after exhausting bucket")
	}

	// Reset and try again.
	err := l.Reset(context.Background(), "key")
	if err != nil {
		t.Fatalf("reset error: %v", err)
	}

	result, _ = l.Allow(context.Background(), "key")
	if !result.Allowed {
		t.Error("should be allowed after reset")
	}
}
