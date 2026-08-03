package httpmw

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// startServer boots a real HTTP server with the middleware applied.
func startServer(t *testing.T, mw *Middleware) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(mw.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	})))
	t.Cleanup(srv.Close)
	return srv
}

func TestIntegration_ConcurrentRequests(t *testing.T) {
	// Burst of 10, refill of 1 token/s: 20 simultaneous requests must
	// yield exactly ~10 successes and ~10 rejections within the test
	// window (refill cannot keep up with the burst).
	mw := New(newTestLimiter(t, 1, 10))
	srv := startServer(t, mw)

	const total = 20
	var allowed, rejected int64
	var wg sync.WaitGroup
	start := make(chan struct{})

	for i := 0; i < total; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			resp, err := http.Get(srv.URL + "/")
			if err != nil {
				t.Errorf("request failed: %v", err)
				return
			}
			defer resp.Body.Close()
			_, _ = io.Copy(io.Discard, resp.Body)
			switch resp.StatusCode {
			case http.StatusOK:
				atomic.AddInt64(&allowed, 1)
			case http.StatusTooManyRequests:
				atomic.AddInt64(&rejected, 1)
			default:
				t.Errorf("unexpected status %d", resp.StatusCode)
			}
		}()
	}
	close(start)
	wg.Wait()

	if allowed+rejected != total {
		t.Fatalf("allowed+rejected = %d, want %d", allowed+rejected, total)
	}
	// Token bucket under concurrency may drift by a couple of requests
	// (float refill precision), so assert with tolerance.
	if allowed < 7 || allowed > 13 {
		t.Errorf("allowed = %d, want ~10 (tolerance 7..13)", allowed)
	}
	if rejected < 7 || rejected > 13 {
		t.Errorf("rejected = %d, want ~10 (tolerance 7..13)", rejected)
	}
}

func TestIntegration_RetryAfterOnRealServer(t *testing.T) {
	mw := New(newTestLimiter(t, 10, 1))
	srv := startServer(t, mw)

	// Exhaust the quota.
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("first request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first status = %d, want 200", resp.StatusCode)
	}

	resp, err = http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("second request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429", resp.StatusCode)
	}
	if got := resp.Header.Get(HeaderRetryAfter); got == "" {
		t.Error("Retry-After header missing")
	}
	if got := resp.Header.Get(HeaderLimit); got != "1" {
		t.Errorf("X-RateLimit-Limit = %q, want 1", got)
	}
}

func TestIntegration_QuotaRecoversAfterWindow(t *testing.T) {
	// burst=2, rate=100/s -> full refill in ~20ms.
	mw := New(newTestLimiter(t, 100, 2))
	srv := startServer(t, mw)

	code := func() int {
		resp, err := http.Get(srv.URL + "/")
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}

	if c := code(); c != http.StatusOK {
		t.Fatalf("#1 status = %d, want 200", c)
	}
	if c := code(); c != http.StatusOK {
		t.Fatalf("#2 status = %d, want 200", c)
	}
	if c := code(); c != http.StatusTooManyRequests {
		t.Fatalf("#3 status = %d, want 429", c)
	}

	time.Sleep(80 * time.Millisecond) // allow refill

	if c := code(); c != http.StatusOK {
		t.Fatalf("after refill status = %d, want 200", c)
	}
}

func TestIntegration_PerClientIsolation(t *testing.T) {
	// httptest server sees every connection from 127.0.0.1, so per-IP keys
	// cannot be distinguished. Use a header key to verify client isolation
	// over a real server. rate=1 keeps refill (1 token/s) out of the
	// test window.
	mw := New(newTestLimiter(t, 1, 2), WithHeaderKey("X-Client"))
	srv := startServer(t, mw)

	do := func(id string) int {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/", nil)
		req.Header.Set("X-Client", id)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}

	if c := do("alice"); c != http.StatusOK {
		t.Fatalf("alice#1 = %d, want 200", c)
	}
	if c := do("alice"); c != http.StatusOK {
		t.Fatalf("alice#2 = %d, want 200", c)
	}
	if c := do("alice"); c != http.StatusTooManyRequests {
		t.Fatalf("alice#3 = %d, want 429", c)
	}
	if c := do("bob"); c != http.StatusOK {
		t.Fatalf("bob#1 = %d, want 200 (isolated)", c)
	}
}
