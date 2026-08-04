package ginmw

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/atop0914/golimiter"
	"github.com/gin-gonic/gin"
)

func newTestLimiter(t *testing.T, rate float64, burst int) *golimiter.Limiter {
	t.Helper()
	l, err := golimiter.New(golimiter.WithAlgorithm(golimiter.NewTokenBucket(rate, burst)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return l
}

func doRequest(r http.Handler, method, path string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestAllow_Basic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mw := New(newTestLimiter(t, 10, 5))

	r := gin.New()
	r.Use(mw)
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	w := doRequest(r, http.MethodGet, "/", nil)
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
	gin.SetMode(gin.TestMode)
	mw := New(newTestLimiter(t, 1, 3))

	r := gin.New()
	r.Use(mw)
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	for i := 0; i < 3; i++ {
		w := doRequest(r, http.MethodGet, "/", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: status = %d, want 200", i+1, w.Code)
		}
	}
	w := doRequest(r, http.MethodGet, "/", nil)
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

func TestDeny_CustomStatusCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mw := New(newTestLimiter(t, 1, 1), WithStatusCode(http.StatusTooManyRequests))

	r := gin.New()
	r.Use(mw)
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	doRequest(r, http.MethodGet, "/", nil)
	w := doRequest(r, http.MethodGet, "/", nil)
	if w.Code != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429", w.Code)
	}
}

func TestKeyIsolation_HeaderKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mw := New(newTestLimiter(t, 1, 2), WithHeaderKey("X-API-Key"))

	r := gin.New()
	r.Use(mw)
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	// Client A exhausts its own quota.
	doRequest(r, http.MethodGet, "/", map[string]string{"X-API-Key": "client-a"})
	doRequest(r, http.MethodGet, "/", map[string]string{"X-API-Key": "client-a"})
	if w := doRequest(r, http.MethodGet, "/", map[string]string{"X-API-Key": "client-a"}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("client-a 3rd request: status = %d, want 429", w.Code)
	}
	// Client B is unaffected.
	if w := doRequest(r, http.MethodGet, "/", map[string]string{"X-API-Key": "client-b"}); w.Code != http.StatusOK {
		t.Fatalf("client-b request: status = %d, want 200", w.Code)
	}
}

func TestIPKey_TrustForwarded(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mw := New(newTestLimiter(t, 1, 1), WithIPKey(true))

	r := gin.New()
	r.Use(mw)
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	// Two different forwarded IPs are treated independently.
	doRequest(r, http.MethodGet, "/", map[string]string{"X-Forwarded-For": "1.1.1.1"})
	if w := doRequest(r, http.MethodGet, "/", map[string]string{"X-Forwarded-For": "1.1.1.1"}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("same IP twice: status = %d, want 429", w.Code)
	}
	if w := doRequest(r, http.MethodGet, "/", map[string]string{"X-Forwarded-For": "2.2.2.2"}); w.Code != http.StatusOK {
		t.Fatalf("different IP: status = %d, want 200", w.Code)
	}
	// X-Real-IP fallback.
	doRequest(r, http.MethodGet, "/", map[string]string{"X-Real-IP": "3.3.3.3"})
	if w := doRequest(r, http.MethodGet, "/", map[string]string{"X-Real-IP": "3.3.3.3"}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("same real IP twice: status = %d, want 429", w.Code)
	}
}

func TestCustomDenyHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	called := false
	mw := New(newTestLimiter(t, 1, 1),
		WithDenyHandler(func(c *gin.Context, result *golimiter.Result) {
			called = true
			c.Header("X-Custom-Deny", "1")
			c.String(http.StatusTeapot, "slow down")
		}))

	r := gin.New()
	r.Use(mw)
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	doRequest(r, http.MethodGet, "/", nil)
	w := doRequest(r, http.MethodGet, "/", nil)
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
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(New(newTestLimiter(t, 1, 5), WithHeaderKey("X-API-Key"), WithFailOpen(true)))
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	// No header -> empty key -> fail-open passes the request through.
	if w := doRequest(r, http.MethodGet, "/", nil); w.Code != http.StatusOK {
		t.Errorf("fail-open: status = %d, want 200", w.Code)
	}
}

func TestFailClosed_MissingKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(New(newTestLimiter(t, 1, 5), WithHeaderKey("X-API-Key")))
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	// No header -> empty key -> fail-closed 500.
	if w := doRequest(r, http.MethodGet, "/", nil); w.Code != http.StatusInternalServerError {
		t.Errorf("fail-closed: status = %d, want 500", w.Code)
	}
}

func TestLimitHeadersDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mw := New(newTestLimiter(t, 10, 5), WithLimitHeaders(false))

	r := gin.New()
	r.Use(mw)
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	w := doRequest(r, http.MethodGet, "/", nil)
	if got := w.Header().Get(HeaderLimit); got != "" {
		t.Errorf("X-RateLimit-Limit = %q, want empty", got)
	}
}

func TestConcurrent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mw := New(newTestLimiter(t, 1, 10))

	r := gin.New()
	r.Use(mw)
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	const total = 20
	var wg sync.WaitGroup
	results := make([]int, total)
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w := doRequest(r, http.MethodGet, "/", nil)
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
	gin.SetMode(gin.TestMode)
	mw := New(newTestLimiter(t, 10, 5), WithHeaderKey("X-API-Key"))

	var gotKey string
	r := gin.New()
	r.Use(mw)
	r.GET("/", func(c *gin.Context) {
		gotKey = KeyFromContext(c)
		c.String(http.StatusOK, "ok")
	})

	doRequest(r, http.MethodGet, "/", map[string]string{"X-API-Key": "k-123"})
	if gotKey != "k-123" {
		t.Errorf("KeyFromContext = %q, want k-123", gotKey)
	}
}

func TestIntegration_RealServer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mw := New(newTestLimiter(t, 1, 2))

	r := gin.New()
	r.Use(mw)
	r.GET("/api", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"message": "hello"})
	})

	srv := httptest.NewServer(r)
	defer srv.Close()

	do := func() (int, string) {
		resp, err := http.Get(srv.URL + "/api")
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

func TestRetryAfterHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mw := New(newTestLimiter(t, 1, 1), WithRetryAfter(false))

	r := gin.New()
	r.Use(mw)
	r.GET("/", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	doRequest(r, http.MethodGet, "/", nil)
	w := doRequest(r, http.MethodGet, "/", nil)
	if got := w.Header().Get(HeaderRetryAfter); got != "" {
		t.Errorf("Retry-After = %q, want empty (disabled)", got)
	}
	// Also verify retryAfterSeconds rounds up correctly.
	secs := retryAfterSeconds(&golimiter.Result{RetryAfter: 1500 * time.Millisecond})
	if secs != 2 {
		t.Errorf("retryAfterSeconds(1.5s) = %d, want 2", secs)
	}
}
