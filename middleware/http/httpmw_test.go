package httpmw

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/atop0914/golimiter"
)

// newTestLimiter builds a limiter with the given rate/burst.
func newTestLimiter(t *testing.T, rate float64, burst int) *golimiter.Limiter {
	t.Helper()
	l, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(rate, burst)),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

// okHandler is a trivial handler that records invocation.
func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
}

// doRequest runs one request through the middleware.
func doRequest(mw *Middleware, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mw.Handler(okHandler()).ServeHTTP(rec, req)
	return rec
}

func TestMiddleware_AllowedAndHeaders(t *testing.T) {
	mw := New(newTestLimiter(t, 100, 5))

	rec := doRequest(mw, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get(HeaderLimit); got != "5" {
		t.Errorf("X-RateLimit-Limit = %q, want 5", got)
	}
	if got := rec.Header().Get(HeaderRemaining); got != "4" {
		t.Errorf("X-RateLimit-Remaining = %q, want 4", got)
	}
	reset := rec.Header().Get(HeaderReset)
	if reset == "" {
		t.Error("X-RateLimit-Reset header missing")
	} else if ts, err := strconv.ParseInt(reset, 10, 64); err != nil || ts < time.Now().Unix() {
		t.Errorf("X-RateLimit-Reset = %q, want future unix ts", reset)
	}
}

func TestMiddleware_Rejected(t *testing.T) {
	mw := New(newTestLimiter(t, 100, 1))

	rec1 := doRequest(mw, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("first status = %d, want 200", rec1.Code)
	}

	rec2 := doRequest(mw, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want 429", rec2.Code)
	}
	if got := rec2.Header().Get(HeaderRemaining); got != "0" {
		t.Errorf("remaining = %q, want 0", got)
	}
	ra := rec2.Header().Get(HeaderRetryAfter)
	if ra == "" {
		t.Error("Retry-After header missing on rejection")
	} else if secs, err := strconv.Atoi(ra); err != nil || secs < 1 {
		t.Errorf("Retry-After = %q, want >= 1", ra)
	}
	if !strings.Contains(rec2.Body.String(), "rate limit exceeded") {
		t.Errorf("body = %q, want rejection message", rec2.Body.String())
	}
}

func TestMiddleware_RetryAfterDisabled(t *testing.T) {
	mw := New(newTestLimiter(t, 100, 1), WithRetryAfter(false))

	doRequest(mw, httptest.NewRequest(http.MethodGet, "/", nil))
	rec := doRequest(mw, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	if got := rec.Header().Get(HeaderRetryAfter); got != "" {
		t.Errorf("Retry-After = %q, want empty", got)
	}
}

func TestMiddleware_LimitHeadersDisabled(t *testing.T) {
	mw := New(newTestLimiter(t, 100, 5), WithLimitHeaders(false))

	rec := doRequest(mw, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get(HeaderLimit); got != "" {
		t.Errorf("X-RateLimit-Limit = %q, want empty", got)
	}
}

func TestMiddleware_CustomStatusCode(t *testing.T) {
	mw := New(newTestLimiter(t, 100, 1), WithStatusCode(http.StatusForbidden))

	doRequest(mw, httptest.NewRequest(http.MethodGet, "/", nil))
	rec := doRequest(mw, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestMiddleware_CustomDenyHandler(t *testing.T) {
	var gotKey string
	mw := New(newTestLimiter(t, 100, 1),
		WithDenyHandler(func(w http.ResponseWriter, r *http.Request, result *golimiter.Result) {
			gotKey = KeyFromContext(r.Context())
			w.Header().Set("X-Custom", "denied")
			w.WriteHeader(http.StatusTeapot)
		}))

	doRequest(mw, httptest.NewRequest(http.MethodGet, "/", nil))
	rec := doRequest(mw, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusTeapot {
		t.Fatalf("status = %d, want 418", rec.Code)
	}
	if got := rec.Header().Get("X-Custom"); got != "denied" {
		t.Errorf("X-Custom = %q, want denied", got)
	}
	if gotKey == "" {
		t.Error("deny handler could not read rate limit key from context")
	}
}

func TestMiddleware_IPKeyIsolation(t *testing.T) {
	mw := New(newTestLimiter(t, 100, 2))

	reqA := httptest.NewRequest(http.MethodGet, "/", nil)
	reqA.RemoteAddr = "10.0.0.1:12345"
	reqB := httptest.NewRequest(http.MethodGet, "/", nil)
	reqB.RemoteAddr = "10.0.0.2:12345"

	// IP A exhausts its quota.
	if rec := doRequest(mw, reqA); rec.Code != http.StatusOK {
		t.Fatalf("A#1 status = %d, want 200", rec.Code)
	}
	if rec := doRequest(mw, reqA); rec.Code != http.StatusOK {
		t.Fatalf("A#2 status = %d, want 200", rec.Code)
	}
	if rec := doRequest(mw, reqA); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("A#3 status = %d, want 429", rec.Code)
	}

	// IP B is unaffected.
	if rec := doRequest(mw, reqB); rec.Code != http.StatusOK {
		t.Fatalf("B#1 status = %d, want 200", rec.Code)
	}
}

func TestMiddleware_ForwardedHeadersNotTrustedByDefault(t *testing.T) {
	mw := New(newTestLimiter(t, 100, 1))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.9:9999"
	req.Header.Set("X-Forwarded-For", "203.0.113.7")

	rec := doRequest(mw, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	// Same RemoteAddr, different XFF: still rate limited -> key is RemoteAddr.
	rec2 := doRequest(mw, req)
	if rec2.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 (XFF must be ignored)", rec2.Code)
	}
}

func TestMiddleware_TrustForwardedHeaders(t *testing.T) {
	// rate=1: refill of a single token takes 1s, so bursts cannot leak
	// across the quick successive requests in this test.
	mw := New(newTestLimiter(t, 1, 1), WithIPKey(true))

	// Two different X-Forwarded-For values behind the same proxy.
	req1 := httptest.NewRequest(http.MethodGet, "/", nil)
	req1.RemoteAddr = "10.0.0.1:1111"
	req1.Header.Set("X-Forwarded-For", "203.0.113.1, 10.0.0.1")
	req2 := httptest.NewRequest(http.MethodGet, "/", nil)
	req2.RemoteAddr = "10.0.0.1:1111"
	req2.Header.Set("X-Forwarded-For", "203.0.113.2, 10.0.0.1")

	if rec := doRequest(mw, req1); rec.Code != http.StatusOK {
		t.Fatalf("xff1 status = %d, want 200", rec.Code)
	}
	if rec := doRequest(mw, req2); rec.Code != http.StatusOK {
		t.Fatalf("xff2 status = %d, want 200 (separate key)", rec.Code)
	}
	if rec := doRequest(mw, req1); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("xff1#2 status = %d, want 429 (same key)", rec.Code)
	}

	// X-Real-IP fallback.
	req3 := httptest.NewRequest(http.MethodGet, "/", nil)
	req3.RemoteAddr = "10.0.0.1:1111"
	req3.Header.Set("X-Real-IP", "203.0.113.9")
	if rec := doRequest(mw, req3); rec.Code != http.StatusOK {
		t.Fatalf("x-real-ip status = %d, want 200", rec.Code)
	}
}

func TestMiddleware_HeaderKey(t *testing.T) {
	mw := New(newTestLimiter(t, 100, 2), WithHeaderKey("X-API-Key"))

	mk := func(k string) *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("X-API-Key", k)
		return req
	}

	if rec := doRequest(mw, mk("key-a")); rec.Code != http.StatusOK {
		t.Fatalf("key-a#1 status = %d, want 200", rec.Code)
	}
	if rec := doRequest(mw, mk("key-a")); rec.Code != http.StatusOK {
		t.Fatalf("key-a#2 status = %d, want 200", rec.Code)
	}
	if rec := doRequest(mw, mk("key-a")); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("key-a#3 status = %d, want 429", rec.Code)
	}
	if rec := doRequest(mw, mk("key-b")); rec.Code != http.StatusOK {
		t.Fatalf("key-b status = %d, want 200 (separate key)", rec.Code)
	}
}

func TestMiddleware_CustomKeyExtractor(t *testing.T) {
	mw := New(newTestLimiter(t, 100, 1),
		WithKeyExtractor(func(r *http.Request) string {
			return r.URL.Query().Get("tenant")
		}))

	req1 := httptest.NewRequest(http.MethodGet, "/?tenant=t1", nil)
	req2 := httptest.NewRequest(http.MethodGet, "/?tenant=t2", nil)

	if rec := doRequest(mw, req1); rec.Code != http.StatusOK {
		t.Fatalf("t1 status = %d, want 200", rec.Code)
	}
	if rec := doRequest(mw, req2); rec.Code != http.StatusOK {
		t.Fatalf("t2 status = %d, want 200", rec.Code)
	}
	if rec := doRequest(mw, req1); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("t1#2 status = %d, want 429", rec.Code)
	}
}

func TestMiddleware_FailClosedOnLimiterError(t *testing.T) {
	// Empty key -> Allow returns ErrInvalidConfig.
	mw := New(newTestLimiter(t, 100, 5),
		WithKeyExtractor(func(r *http.Request) string { return "" }))

	rec := doRequest(mw, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (fail-closed)", rec.Code)
	}
}

func TestMiddleware_FailOpenOnLimiterError(t *testing.T) {
	mw := New(newTestLimiter(t, 100, 5),
		WithKeyExtractor(func(r *http.Request) string { return "" }),
		WithFailOpen(true))

	rec := doRequest(mw, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (fail-open)", rec.Code)
	}
}

func TestMiddleware_KeyInContext(t *testing.T) {
	mw := New(newTestLimiter(t, 100, 5), WithHeaderKey("X-User"))

	var got string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = KeyFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-User", "alice")

	rec := httptest.NewRecorder()
	mw.Handler(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got != "alice" {
		t.Errorf("key from context = %q, want alice", got)
	}
}

func TestMiddleware_ResultInContext(t *testing.T) {
	mw := New(newTestLimiter(t, 1, 1), WithHeaderKey("X-User"))

	var gotResult *golimiter.Result
	var gotOK bool
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotResult, gotOK = ResultFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})

	req := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("X-User", "bob")
		return r
	}

	// Allowed request.
	rec := httptest.NewRecorder()
	mw.Handler(next).ServeHTTP(rec, req())
	if !gotOK || gotResult == nil || !gotResult.Allowed {
		t.Fatalf("allowed: ok=%v result=%+v, want allowed result", gotOK, gotResult)
	}
	if gotResult.Limit != 1 {
		t.Errorf("allowed result limit = %d, want 1", gotResult.Limit)
	}

	// Rejected request: the deny path does not reach next, but the result
	// must still be observable via the observer hook below.
	rec = httptest.NewRecorder()
	mw.Handler(next).ServeHTTP(rec, req())
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rejected status = %d, want 429", rec.Code)
	}
}

func TestMiddleware_ResultObserverFiresOnAllowAndReject(t *testing.T) {
	var calls []bool
	mw := New(newTestLimiter(t, 1, 1),
		WithHeaderKey("X-User"),
		WithResultObserver(func(r *http.Request, result *golimiter.Result, d time.Duration) {
			calls = append(calls, result.Allowed)
		}))

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	req := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("X-User", "carol")
		return r
	}

	mw.Handler(next).ServeHTTP(httptest.NewRecorder(), req()) // allowed
	mw.Handler(next).ServeHTTP(httptest.NewRecorder(), req()) // rejected

	if len(calls) != 2 {
		t.Fatalf("observer called %d times, want 2", len(calls))
	}
	if calls[0] != true || calls[1] != false {
		t.Errorf("observer sequence = %v, want [true false]", calls)
	}
}

func TestMiddleware_PathKey(t *testing.T) {
	mw := New(newTestLimiter(t, 100, 1), WithKeyExtractor(PathKey()))

	if rec := doRequest(mw, httptest.NewRequest(http.MethodGet, "/a", nil)); rec.Code != http.StatusOK {
		t.Fatalf("/a#1 status = %d, want 200", rec.Code)
	}
	if rec := doRequest(mw, httptest.NewRequest(http.MethodGet, "/b", nil)); rec.Code != http.StatusOK {
		t.Fatalf("/b status = %d, want 200 (separate key)", rec.Code)
	}
	if rec := doRequest(mw, httptest.NewRequest(http.MethodGet, "/a", nil)); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("/a#2 status = %d, want 429", rec.Code)
	}
}

func TestMiddleware_KeyFuncVariadicIPKey(t *testing.T) {
	mw := New(newTestLimiter(t, 100, 1), WithIPKey())

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "192.168.1.10:8080"
	if rec := doRequest(mw, req); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec := doRequest(mw, req); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
}
