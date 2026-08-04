package fibermw

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/atop0914/golimiter"
	"github.com/gofiber/fiber/v2"
)

func newTestLimiter(t *testing.T, rate float64, burst int) *golimiter.Limiter {
	t.Helper()
	l, err := golimiter.New(golimiter.WithAlgorithm(golimiter.NewTokenBucket(rate, burst)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return l
}

func doRequest(app *fiber.App, method, path string, hdr map[string]string) *http.Response {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req)
	if err != nil {
		panic(err)
	}
	return resp
}

func newFiberApp(mw fiber.Handler) *fiber.App {
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Use(mw)
	app.Get("/", func(c *fiber.Ctx) error {
		return c.SendString("ok")
	})
	return app
}

func TestAllow_Basic(t *testing.T) {
	app := newFiberApp(New(newTestLimiter(t, 10, 5)))

	resp := doRequest(app, http.MethodGet, "/", nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get(HeaderLimit); got != "5" {
		t.Errorf("X-RateLimit-Limit = %q, want 5", got)
	}
	if got := resp.Header.Get(HeaderRemaining); got != "4" {
		t.Errorf("X-RateLimit-Remaining = %q, want 4", got)
	}
	if got := resp.Header.Get(HeaderReset); got == "" {
		t.Error("X-RateLimit-Reset header missing")
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok" {
		t.Errorf("body = %q, want ok", string(body))
	}
}

func TestDeny_ExceedLimit(t *testing.T) {
	app := newFiberApp(New(newTestLimiter(t, 1, 3)))

	for i := 0; i < 3; i++ {
		resp := doRequest(app, http.MethodGet, "/", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d: status = %d, want 200", i+1, resp.StatusCode)
		}
		resp.Body.Close()
	}
	resp := doRequest(app, http.MethodGet, "/", nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", resp.StatusCode)
	}
	if got := resp.Header.Get(HeaderRetryAfter); got == "" || got == "0" {
		t.Errorf("Retry-After = %q, want >= 1", got)
	}
	body, _ := io.ReadAll(resp.Body)
	if len(body) == 0 {
		t.Error("deny body empty")
	}
}

func TestKeyIsolation_HeaderKey(t *testing.T) {
	app := newFiberApp(New(newTestLimiter(t, 1, 2), WithHeaderKey("X-API-Key")))

	doRequest(app, http.MethodGet, "/", map[string]string{"X-API-Key": "client-a"}).Body.Close()
	doRequest(app, http.MethodGet, "/", map[string]string{"X-API-Key": "client-a"}).Body.Close()
	if resp := doRequest(app, http.MethodGet, "/", map[string]string{"X-API-Key": "client-a"}); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("client-a 3rd request: status = %d, want 429", resp.StatusCode)
	}
	if resp := doRequest(app, http.MethodGet, "/", map[string]string{"X-API-Key": "client-b"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("client-b request: status = %d, want 200", resp.StatusCode)
	}
}

func TestIPKey_TrustForwarded(t *testing.T) {
	app := newFiberApp(New(newTestLimiter(t, 1, 1), WithIPKey(true)))

	doRequest(app, http.MethodGet, "/", map[string]string{"X-Forwarded-For": "1.1.1.1"}).Body.Close()
	if resp := doRequest(app, http.MethodGet, "/", map[string]string{"X-Forwarded-For": "1.1.1.1"}); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("same IP twice: status = %d, want 429", resp.StatusCode)
	}
	if resp := doRequest(app, http.MethodGet, "/", map[string]string{"X-Forwarded-For": "2.2.2.2"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("different IP: status = %d, want 200", resp.StatusCode)
	}
	doRequest(app, http.MethodGet, "/", map[string]string{"X-Real-IP": "3.3.3.3"}).Body.Close()
	if resp := doRequest(app, http.MethodGet, "/", map[string]string{"X-Real-IP": "3.3.3.3"}); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("same real IP twice: status = %d, want 429", resp.StatusCode)
	}
}

func TestCustomDenyHandler(t *testing.T) {
	called := false
	mw := New(newTestLimiter(t, 1, 1),
		WithDenyHandler(func(c *fiber.Ctx, result *golimiter.Result) {
			called = true
			c.Set("X-Custom-Deny", "1")
			_ = c.Status(http.StatusTeapot).SendString("slow down")
		}))
	app := newFiberApp(mw)

	doRequest(app, http.MethodGet, "/", nil).Body.Close()
	resp := doRequest(app, http.MethodGet, "/", nil)
	defer resp.Body.Close()
	if !called {
		t.Error("custom deny handler not called")
	}
	if resp.StatusCode != http.StatusTeapot {
		t.Errorf("status = %d, want 418", resp.StatusCode)
	}
	if got := resp.Header.Get("X-Custom-Deny"); got != "1" {
		t.Errorf("X-Custom-Deny = %q, want 1", got)
	}
}

func TestFailOpen_MissingKey(t *testing.T) {
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Use(New(newTestLimiter(t, 1, 5), WithHeaderKey("X-API-Key"), WithFailOpen(true)))
	app.Get("/", func(c *fiber.Ctx) error { return c.SendString("ok") })

	if resp := doRequest(app, http.MethodGet, "/", nil); resp.StatusCode != http.StatusOK {
		t.Errorf("fail-open: status = %d, want 200", resp.StatusCode)
	}
}

func TestFailClosed_MissingKey(t *testing.T) {
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Use(New(newTestLimiter(t, 1, 5), WithHeaderKey("X-API-Key")))
	app.Get("/", func(c *fiber.Ctx) error { return c.SendString("ok") })

	if resp := doRequest(app, http.MethodGet, "/", nil); resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("fail-closed: status = %d, want 500", resp.StatusCode)
	}
}

func TestConcurrent(t *testing.T) {
	app := newFiberApp(New(newTestLimiter(t, 1, 10)))

	const total = 20
	var wg sync.WaitGroup
	results := make([]int, total)
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			resp := doRequest(app, http.MethodGet, "/", nil)
			defer resp.Body.Close()
			results[i] = resp.StatusCode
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
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Use(New(newTestLimiter(t, 10, 5), WithHeaderKey("X-API-Key")))
	app.Get("/", func(c *fiber.Ctx) error {
		gotKey = KeyFromContext(c)
		return c.SendString("ok")
	})

	doRequest(app, http.MethodGet, "/", map[string]string{"X-API-Key": "k-789"}).Body.Close()
	if gotKey != "k-789" {
		t.Errorf("KeyFromContext = %q, want k-789", gotKey)
	}
}

func TestIntegration_RealServer(t *testing.T) {
	app := newFiberApp(New(newTestLimiter(t, 1, 2)))

	// app.Test() runs the full fiber HTTP stack through an in-process
	// httptest server.
	do := func() (int, string) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		resp, err := app.Test(req)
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
