package echomw

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/atop0914/golimiter"
	"github.com/labstack/echo/v4"
)

func newTestLimiter(t *testing.T, rate float64, burst int) *golimiter.Limiter {
	t.Helper()
	l, err := golimiter.New(golimiter.WithAlgorithm(golimiter.NewTokenBucket(rate, burst)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return l
}

func doRequest(e *echo.Echo, method, path string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.ServeHTTP(w, req)
	return w
}

func newEcho(mw echo.MiddlewareFunc) *echo.Echo {
	e := echo.New()
	e.Use(mw)
	e.GET("/", func(c echo.Context) error {
		return c.String(http.StatusOK, "ok")
	})
	return e
}

func TestAllow_Basic(t *testing.T) {
	e := newEcho(New(newTestLimiter(t, 10, 5)))

	w := doRequest(e, http.MethodGet, "/", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if got := w.Header().Get(HeaderLimit); got != "5" {
		t.Errorf("X-RateLimit-Limit = %q, want 5", got)
	}
	if got := w.Header().Get(HeaderRemaining); got != "4" {
		t.Errorf("X-RateLimit-Remaining = %q, want 4", got)
	}
	if got := w.Header().Get(HeaderReset); got == "" {
		t.Error("X-RateLimit-Reset header missing")
	}
	if got := w.Body.String(); got != "ok" {
		t.Errorf("body = %q, want ok", got)
	}
}

func TestDeny_ExceedLimit(t *testing.T) {
	e := newEcho(New(newTestLimiter(t, 1, 3)))

	for i := 0; i < 3; i++ {
		if w := doRequest(e, http.MethodGet, "/", nil); w.Code != http.StatusOK {
			t.Fatalf("request %d: status = %d, want 200", i+1, w.Code)
		}
	}
	w := doRequest(e, http.MethodGet, "/", nil)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", w.Code)
	}
	if got := w.Header().Get(HeaderRetryAfter); got == "" || got == "0" {
		t.Errorf("Retry-After = %q, want >= 1", got)
	}
	if got := w.Body.String(); got == "" {
		t.Error("deny body empty")
	}
}

func TestKeyIsolation_HeaderKey(t *testing.T) {
	e := newEcho(New(newTestLimiter(t, 1, 2), WithHeaderKey("X-API-Key")))

	doRequest(e, http.MethodGet, "/", map[string]string{"X-API-Key": "client-a"})
	doRequest(e, http.MethodGet, "/", map[string]string{"X-API-Key": "client-a"})
	if w := doRequest(e, http.MethodGet, "/", map[string]string{"X-API-Key": "client-a"}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("client-a 3rd request: status = %d, want 429", w.Code)
	}
	if w := doRequest(e, http.MethodGet, "/", map[string]string{"X-API-Key": "client-b"}); w.Code != http.StatusOK {
		t.Fatalf("client-b request: status = %d, want 200", w.Code)
	}
}

func TestIPKey_TrustForwarded(t *testing.T) {
	e := newEcho(New(newTestLimiter(t, 1, 1), WithIPKey(true)))

	doRequest(e, http.MethodGet, "/", map[string]string{"X-Forwarded-For": "1.1.1.1"})
	if w := doRequest(e, http.MethodGet, "/", map[string]string{"X-Forwarded-For": "1.1.1.1"}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("same IP twice: status = %d, want 429", w.Code)
	}
	if w := doRequest(e, http.MethodGet, "/", map[string]string{"X-Forwarded-For": "2.2.2.2"}); w.Code != http.StatusOK {
		t.Fatalf("different IP: status = %d, want 200", w.Code)
	}
	doRequest(e, http.MethodGet, "/", map[string]string{"X-Real-IP": "3.3.3.3"})
	if w := doRequest(e, http.MethodGet, "/", map[string]string{"X-Real-IP": "3.3.3.3"}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("same real IP twice: status = %d, want 429", w.Code)
	}
}

func TestCustomDenyHandler(t *testing.T) {
	called := false
	mw := New(newTestLimiter(t, 1, 1),
		WithDenyHandler(func(c echo.Context, result *golimiter.Result) {
			called = true
			c.Response().Header().Set("X-Custom-Deny", "1")
			_ = c.String(http.StatusTeapot, "slow down")
		}))
	e := newEcho(mw)

	doRequest(e, http.MethodGet, "/", nil)
	w := doRequest(e, http.MethodGet, "/", nil)
	if !called {
		t.Error("custom deny handler not called")
	}
	if w.Code != http.StatusTeapot {
		t.Errorf("status = %d, want 418", w.Code)
	}
	if got := w.Header().Get("X-Custom-Deny"); got != "1" {
		t.Errorf("X-Custom-Deny = %q, want 1", got)
	}
}

func TestFailOpen_MissingKey(t *testing.T) {
	e := echo.New()
	e.Use(New(newTestLimiter(t, 1, 5), WithHeaderKey("X-API-Key"), WithFailOpen(true)))
	e.GET("/", func(c echo.Context) error { return c.String(http.StatusOK, "ok") })

	if w := doRequest(e, http.MethodGet, "/", nil); w.Code != http.StatusOK {
		t.Errorf("fail-open: status = %d, want 200", w.Code)
	}
}

func TestFailClosed_MissingKey(t *testing.T) {
	e := echo.New()
	e.Use(New(newTestLimiter(t, 1, 5), WithHeaderKey("X-API-Key")))
	e.GET("/", func(c echo.Context) error { return c.String(http.StatusOK, "ok") })

	if w := doRequest(e, http.MethodGet, "/", nil); w.Code != http.StatusInternalServerError {
		t.Errorf("fail-closed: status = %d, want 500", w.Code)
	}
}

func TestConcurrent(t *testing.T) {
	e := newEcho(New(newTestLimiter(t, 1, 10)))

	const total = 20
	var wg sync.WaitGroup
	results := make([]int, total)
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := doRequest(e, http.MethodGet, "/", nil)
			results[i] = w.Code
		}(i)
	}
	wg.Wait()

	allowed, denied := 0, 0
	for _, code := range results {
		switch code {
		case http.StatusOK:
			allowed++
		case http.StatusTooManyRequests:
			denied++
		default:
			t.Fatalf("unexpected status %d", code)
		}
	}
	if allowed != 10 || denied != 10 {
		t.Errorf("allowed=%d denied=%d, want 10/10", allowed, denied)
	}
}

func TestKeyFromContext(t *testing.T) {
	var gotKey string
	e := echo.New()
	e.Use(New(newTestLimiter(t, 10, 5), WithHeaderKey("X-API-Key")))
	e.GET("/", func(c echo.Context) error {
		gotKey = KeyFromContext(c)
		return c.String(http.StatusOK, "ok")
	})

	doRequest(e, http.MethodGet, "/", map[string]string{"X-API-Key": "k-456"})
	if gotKey != "k-456" {
		t.Errorf("KeyFromContext = %q, want k-456", gotKey)
	}
}

func TestIntegration_RealServer(t *testing.T) {
	e := newEcho(New(newTestLimiter(t, 1, 2)))

	srv := httptest.NewServer(e)
	defer srv.Close()

	do := func() (int, string) {
		resp, err := http.Get(srv.URL + "/")
		if err != nil {
			t.Fatalf("GET: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	if code, _ := do(); code != http.StatusOK {
		t.Fatalf("1st: status = %d, want 200", code)
	}
	if code, _ := do(); code != http.StatusOK {
		t.Fatalf("2nd: status = %d, want 200", code)
	}
	code, body := do()
	if code != http.StatusTooManyRequests {
		t.Fatalf("3rd: status = %d, want 429", code)
	}
	if body == "" {
		t.Error("deny body empty")
	}
}

func TestRetryAfterSeconds(t *testing.T) {
	if got := retryAfterSeconds(&golimiter.Result{RetryAfter: 1500 * time.Millisecond}); got != 2 {
		t.Errorf("retryAfterSeconds(1.5s) = %d, want 2", got)
	}
	if got := retryAfterSeconds(&golimiter.Result{RetryAfter: 0}); got != 1 {
		t.Errorf("retryAfterSeconds(0) = %d, want 1 (minimum)", got)
	}
}
