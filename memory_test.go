package golimiter

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestMemoryStore_GetSet(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	t.Run("get nonexistent key", func(t *testing.T) {
		_, err := store.Get(ctx, "nonexistent")
		if err != ErrKeyNotFound {
			t.Errorf("expected ErrKeyNotFound, got %v", err)
		}
	})

	t.Run("set and get", func(t *testing.T) {
		state := &State{Count: 42, Tokens: 10.5}
		err := store.Set(ctx, "key1", state, 0)
		if err != nil {
			t.Fatalf("set error: %v", err)
		}

		got, err := store.Get(ctx, "key1")
		if err != nil {
			t.Fatalf("get error: %v", err)
		}
		if got.Count != 42 {
			t.Errorf("count = %d, want 42", got.Count)
		}
		if got.Tokens != 10.5 {
			t.Errorf("tokens = %f, want 10.5", got.Tokens)
		}
	})

	t.Run("set with TTL expires", func(t *testing.T) {
		state := &State{Count: 1}
		err := store.Set(ctx, "ttl-key", state, 10*time.Millisecond)
		if err != nil {
			t.Fatalf("set error: %v", err)
		}

		// Should exist immediately.
		_, err = store.Get(ctx, "ttl-key")
		if err != nil {
			t.Fatalf("get error: %v", err)
		}

		// Wait for expiration.
		time.Sleep(15 * time.Millisecond)
		_, err = store.Get(ctx, "ttl-key")
		if err != ErrKeyNotFound {
			t.Errorf("expected ErrKeyNotFound after TTL, got %v", err)
		}
	})
}

func TestMemoryStore_Delete(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	store.Set(ctx, "key", &State{Count: 1}, 0)
	err := store.Delete(ctx, "key")
	if err != nil {
		t.Fatalf("delete error: %v", err)
	}

	_, err = store.Get(ctx, "key")
	if err != ErrKeyNotFound {
		t.Errorf("expected ErrKeyNotFound after delete, got %v", err)
	}
}

func TestMemoryStore_Increment(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	t.Run("first increment creates entry", func(t *testing.T) {
		val, err := store.Increment(ctx, "counter", 1, time.Minute)
		if err != nil {
			t.Fatalf("increment error: %v", err)
		}
		if val != 1 {
			t.Errorf("val = %d, want 1", val)
		}
	})

	t.Run("subsequent increments", func(t *testing.T) {
		for i := 2; i <= 5; i++ {
			val, err := store.Increment(ctx, "counter", 1, time.Minute)
			if err != nil {
				t.Fatalf("increment error: %v", err)
			}
			if val != int64(i) {
				t.Errorf("val = %d, want %d", val, i)
			}
		}
	})

	t.Run("expired key re-creates", func(t *testing.T) {
		store.Increment(ctx, "expire-counter", 1, 10*time.Millisecond)
		time.Sleep(15 * time.Millisecond)

		val, err := store.Increment(ctx, "expire-counter", 10, time.Minute)
		if err != nil {
			t.Fatalf("increment error: %v", err)
		}
		if val != 10 {
			t.Errorf("val = %d, want 10 (re-created)", val)
		}
	})
}

func TestMemoryStore_Cleanup(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	// Add some entries with short TTL.
	for i := 0; i < 5; i++ {
		store.Set(ctx, "short-"+string(rune('a'+i)), &State{Count: 1}, 10*time.Millisecond)
	}
	// Add some entries without TTL.
	for i := 0; i < 3; i++ {
		store.Set(ctx, "long-"+string(rune('a'+i)), &State{Count: 1}, 0)
	}

	if store.Size() != 8 {
		t.Errorf("size = %d, want 8", store.Size())
	}

	time.Sleep(15 * time.Millisecond)
	store.Cleanup()

	if store.Size() != 3 {
		t.Errorf("size after cleanup = %d, want 3", store.Size())
	}
}

func TestMemoryStore_Concurrent(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			key := "concurrent-key"
			store.Increment(ctx, key, 1, time.Minute)
			store.Get(ctx, key)
		}(i)
	}

	wg.Wait()
	// Just verify no panics or deadlocks.
}

func TestMemoryStore_CopyState(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	original := &State{
		Count:    42,
		Tokens:   10.5,
		Metadata: map[string]interface{}{"foo": "bar"},
	}
	store.Set(ctx, "key", original, 0)

	// Modify original after set.
	original.Count = 99
	original.Metadata["foo"] = "modified"

	// Retrieved state should be unchanged.
	got, _ := store.Get(ctx, "key")
	if got.Count != 42 {
		t.Errorf("count = %d, want 42 (should be copy)", got.Count)
	}
	if got.Metadata["foo"] != "bar" {
		t.Errorf("metadata[foo] = %v, want bar (should be copy)", got.Metadata["foo"])
	}
}
