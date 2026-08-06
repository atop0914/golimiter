package redisstore_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/atop0914/golimiter"
	"github.com/atop0914/golimiter/store/redis"
	"github.com/redis/go-redis/v9"
)

// Compile-time assertion: RedisStore implements golimiter.Store.
var _ golimiter.Store = (*redisstore.RedisStore)(nil)

// newTestStore starts an in-memory miniredis server and wraps it in a RedisStore.
func newTestStore(t *testing.T, opts ...redisstore.Option) (*redisstore.RedisStore, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { client.Close() })
	return redisstore.New(client, opts...), mr
}

func TestGetNotFound(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()

	if _, err := s.Get(ctx, "missing"); err != golimiter.ErrKeyNotFound {
		t.Fatalf("expected ErrKeyNotFound, got %v", err)
	}
}

func TestSetGetRoundTrip(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()

	state := &golimiter.State{
		Count:       7,
		Tokens:      3.5,
		LastRefill:  time.Now().Add(-time.Minute).Truncate(time.Millisecond),
		WindowStart: time.Now().Truncate(time.Millisecond),
		Metadata: map[string]interface{}{
			"algo": "sliding_window_counter",
			"n":    int64(42),
		},
	}

	if err := s.Set(ctx, "user:1", state, 0); err != nil {
		t.Fatalf("Set: %v", err)
	}

	got, err := s.Get(ctx, "user:1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got.Count != state.Count {
		t.Errorf("Count = %d, want %d", got.Count, state.Count)
	}
	if got.Tokens != state.Tokens {
		t.Errorf("Tokens = %f, want %f", got.Tokens, state.Tokens)
	}
	if !got.LastRefill.Equal(state.LastRefill) {
		t.Errorf("LastRefill = %v, want %v", got.LastRefill, state.LastRefill)
	}
	if !got.WindowStart.Equal(state.WindowStart) {
		t.Errorf("WindowStart = %v, want %v", got.WindowStart, state.WindowStart)
	}
	if got.Metadata["algo"] != "sliding_window_counter" {
		t.Errorf("Metadata[algo] = %v", got.Metadata["algo"])
	}
	if got.Metadata["n"] != float64(42) {
		// JSON round-trips int64 through float64.
		t.Errorf("Metadata[n] = %v (%T), want float64(42)", got.Metadata["n"], got.Metadata["n"])
	}
}

func TestSetTTLExpiry(t *testing.T) {
	s, mr := newTestStore(t)
	ctx := context.Background()

	if err := s.Set(ctx, "temp", &golimiter.State{Count: 1}, 10*time.Second); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if _, err := s.Get(ctx, "temp"); err != nil {
		t.Fatalf("Get before expiry: %v", err)
	}

	mr.FastForward(11 * time.Second)

	if _, err := s.Get(ctx, "temp"); err != golimiter.ErrKeyNotFound {
		t.Fatalf("expected ErrKeyNotFound after TTL, got %v", err)
	}
}

func TestSetNoTTLNeverExpires(t *testing.T) {
	s, mr := newTestStore(t)
	ctx := context.Background()

	if err := s.Set(ctx, "forever", &golimiter.State{Count: 5}, 0); err != nil {
		t.Fatalf("Set: %v", err)
	}
	mr.FastForward(time.Hour)

	got, err := s.Get(ctx, "forever")
	if err != nil {
		t.Fatalf("Get after 1h without TTL: %v", err)
	}
	if got.Count != 5 {
		t.Errorf("Count = %d, want 5", got.Count)
	}
}

func TestDelete(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()

	if err := s.Set(ctx, "k", &golimiter.State{Count: 3}, 0); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if err := s.Delete(ctx, "k"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Get(ctx, "k"); err != golimiter.ErrKeyNotFound {
		t.Fatalf("expected ErrKeyNotFound after delete, got %v", err)
	}

	// Deleting a missing key is not an error.
	if err := s.Delete(ctx, "never-existed"); err != nil {
		t.Fatalf("Delete missing key: %v", err)
	}
}

func TestIncrementCreatesWithInitial(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()

	got, err := s.Increment(ctx, "counter", 10, time.Minute)
	if err != nil {
		t.Fatalf("Increment: %v", err)
	}
	if got != 10 {
		t.Fatalf("first Increment = %d, want 10", got)
	}

	got, err = s.Increment(ctx, "counter", 10, time.Minute)
	if err != nil {
		t.Fatalf("Increment: %v", err)
	}
	if got != 11 {
		t.Fatalf("second Increment = %d, want 11", got)
	}
}

func TestIncrementTTLExpiryRestarts(t *testing.T) {
	s, mr := newTestStore(t)
	ctx := context.Background()

	if _, err := s.Increment(ctx, "c", 5, 10*time.Second); err != nil {
		t.Fatalf("Increment: %v", err)
	}
	mr.FastForward(11 * time.Second)

	// Key expired -> starts over from initial.
	got, err := s.Increment(ctx, "c", 5, 10*time.Second)
	if err != nil {
		t.Fatalf("Increment: %v", err)
	}
	if got != 5 {
		t.Fatalf("Increment after expiry = %d, want 5", got)
	}
}

func TestIncrementRefreshesTTL(t *testing.T) {
	s, mr := newTestStore(t)
	ctx := context.Background()

	if _, err := s.Increment(ctx, "active", 1, 10*time.Second); err != nil {
		t.Fatalf("Increment: %v", err)
	}

	// Advance 6s (still alive), increment again -> TTL resets to 10s.
	mr.FastForward(6 * time.Second)
	if _, err := s.Increment(ctx, "active", 1, 10*time.Second); err != nil {
		t.Fatalf("Increment: %v", err)
	}

	// Advance 6s more: 12s since the *refreshed* TTL -> still alive.
	mr.FastForward(6 * time.Second)
	if _, err := s.Get(ctx, "active"); err != nil {
		t.Fatalf("expected key alive after TTL refresh, got %v", err)
	}

	// Advance past the refreshed TTL -> expired.
	mr.FastForward(5 * time.Second)
	if _, err := s.Get(ctx, "active"); err != golimiter.ErrKeyNotFound {
		t.Fatalf("expected ErrKeyNotFound after refreshed TTL, got %v", err)
	}
}

func TestIncrementConcurrentAtomic(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()

	const goroutines = 50
	var wg sync.WaitGroup
	errs := make(chan error, goroutines)

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Initial value 1: exactly one goroutine should create the key,
			// the remaining 49 must INCR it. Total must be exactly 50.
			_, err := s.Increment(ctx, "atomic", 1, time.Minute)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Increment: %v", err)
		}
	}

	got, err := s.Get(ctx, "atomic")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Count != goroutines {
		t.Fatalf("final Count = %d, want %d (atomic create-or-increment)", got.Count, goroutines)
	}
}

func TestPrefixIsolation(t *testing.T) {
	s1, _ := newTestStore(t, redisstore.WithPrefix("app1:"))
	s2, _ := newTestStore(t, redisstore.WithPrefix("app2:"))

	ctx := context.Background()
	if err := s1.Set(ctx, "user", &golimiter.State{Count: 1}, 0); err != nil {
		t.Fatalf("s1.Set: %v", err)
	}

	// Same logical key in different namespace -> not visible to s2.
	if _, err := s2.Get(ctx, "user"); err != golimiter.ErrKeyNotFound {
		t.Fatalf("expected ErrKeyNotFound in s2, got %v", err)
	}

	// s1 still sees it.
	if got, err := s1.Get(ctx, "user"); err != nil || got.Count != 1 {
		t.Fatalf("s1.Get = %+v, %v", got, err)
	}
}

func TestEmptyPrefix(t *testing.T) {
	s, mr := newTestStore(t, redisstore.WithPrefix(""))
	ctx := context.Background()

	if err := s.Set(ctx, "noprefix", &golimiter.State{Count: 9}, 0); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if !mr.Exists("noprefix") {
		t.Fatalf("expected raw key %q without prefix", "noprefix")
	}
}

func TestGobEncodingRoundTrip(t *testing.T) {
	s, _ := newTestStore(t, redisstore.WithEncoding(redisstore.EncodingGob))
	ctx := context.Background()

	state := &golimiter.State{
		Count:       12,
		Tokens:      6.25,
		LastRefill:  time.Now().Add(-30 * time.Second).Truncate(time.Millisecond),
		WindowStart: time.Now().Truncate(time.Millisecond),
		Metadata:    map[string]interface{}{"algo": "gcra", "burst": int64(20)},
	}
	if err := s.Set(ctx, "gob:1", state, 0); err != nil {
		t.Fatalf("Set (gob): %v", err)
	}

	got, err := s.Get(ctx, "gob:1")
	if err != nil {
		t.Fatalf("Get (gob): %v", err)
	}
	if got.Count != 12 || got.Tokens != 6.25 {
		t.Errorf("gob round-trip mismatch: %+v", got)
	}
	if !got.LastRefill.Equal(state.LastRefill) || !got.WindowStart.Equal(state.WindowStart) {
		t.Errorf("gob time round-trip mismatch: %+v", got)
	}
	if got.Metadata["burst"] != int64(20) {
		t.Errorf("gob Metadata[burst] = %v (%T), want int64(20)", got.Metadata["burst"], got.Metadata["burst"])
	}
}

func TestIncrementSubMillisecondTTL(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()

	// TTL < 1ms must not be treated as "no expiry" (or zero TTL).
	got, err := s.Increment(ctx, "tiny", 1, 500*time.Microsecond)
	if err != nil {
		t.Fatalf("Increment: %v", err)
	}
	if got != 1 {
		t.Fatalf("Increment = %d, want 1", got)
	}
}

func TestLimiterIntegration(t *testing.T) {
	s, _ := newTestStore(t)
	ctx := context.Background()

	l, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewSlidingWindowLog(10, time.Minute)),
		golimiter.WithStore(s),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer l.Close()

	// First request allowed.
	res, err := l.Allow(ctx, "ip:1.2.3.4")
	if err != nil {
		t.Fatalf("Allow: %v", err)
	}
	if !res.Allowed {
		t.Fatalf("first request should be allowed: %+v", res)
	}

	// Reset clears state and the next request is allowed again.
	if err := l.Reset(ctx, "ip:1.2.3.4"); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if res, err := l.Allow(ctx, "ip:1.2.3.4"); err != nil || !res.Allowed {
		t.Fatalf("Allow after Reset: %+v, %v", res, err)
	}

	// Store is wired through.
	if l.Store() != s {
		t.Fatal("Limiter.Store() should return the RedisStore")
	}
}

func TestClose(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	s := redisstore.New(client)

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Double close is tolerated by go-redis.
	_ = s.Close()
}
