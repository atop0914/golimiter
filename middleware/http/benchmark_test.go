package httpmw

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/atop0914/golimiter"
)

func benchLimiter(rate float64, burst int) *golimiter.Limiter {
	l, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(rate, burst)),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		panic(err)
	}
	return l
}

// BenchmarkMiddleware_Allowed measures the per-request overhead on the
// happy path (request allowed, headers written).
func BenchmarkMiddleware_Allowed(b *testing.B) {
	mw := New(benchLimiter(1e9, 1e9))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		mw.Handler(next).ServeHTTP(rec, req)
	}
}

// BenchmarkMiddleware_Denied measures the rejection path (429 + Retry-After).
func BenchmarkMiddleware_Denied(b *testing.B) {
	mw := New(benchLimiter(0.0001, 1))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		mw.Handler(next).ServeHTTP(rec, req)
	}
}

// BenchmarkMiddleware_IPKeyIsolation benchmarks per-IP key extraction
// plus an allow decision with a large quota.
func BenchmarkMiddleware_IPKeyIsolation(b *testing.B) {
	mw := New(benchLimiter(1e9, 1e9), WithIPKey())
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.42:54321"
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		mw.Handler(next).ServeHTTP(rec, req)
	}
}
