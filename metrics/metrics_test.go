package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/atop0914/golimiter"
	"github.com/prometheus/client_golang/prometheus"
)

func newTestMetrics(t *testing.T) *Metrics {
	t.Helper()
	m := New(WithNamespace("golimiter_test"))
	return m
}

// gatherText renders all metrics in Prometheus text format.
func gatherText(t *testing.T, m *Metrics) string {
	t.Helper()
	req := httptest.NewRequest("GET", "/metrics", nil)
	rr := httptest.NewRecorder()
	m.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("metrics handler status = %d, want 200", rr.Code)
	}
	if ct := rr.Header().Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Fatalf("metrics content-type = %q, want text/plain", ct)
	}
	return rr.Body.String()
}

func TestNew_RegistersDefaultMetrics(t *testing.T) {
	m := newTestMetrics(t)
	// Metric families appear in the exposition output once they carry at
	// least one series; seed each family with a sample first.
	m.Record(context.Background(), "seed", "token_bucket", &golimiter.Result{Allowed: true, Limit: 1, Remaining: 0})
	m.Record(context.Background(), "seed", "token_bucket", &golimiter.Result{Allowed: false, Limit: 1, Remaining: 0})
	m.ObserveDuration("seed", "token_bucket", true, time.Microsecond)
	text := gatherText(t, m)
	for _, family := range []string{
		"golimiter_test_requests_total",
		"golimiter_test_blocked_total",
		"golimiter_test_request_duration_seconds",
	} {
		if !strings.Contains(text, family) {
			t.Errorf("metrics output missing %q", family)
		}
	}
}

func TestRecord_CountsAllowedAndBlocked(t *testing.T) {
	m := newTestMetrics(t)

	allowed := &golimiter.Result{Allowed: true, Limit: 10, Remaining: 9}
	blocked := &golimiter.Result{Allowed: false, Limit: 10, Remaining: 0, RetryAfter: time.Second}

	m.Record(context.Background(), "user-1", "token_bucket", allowed)
	m.Record(context.Background(), "user-1", "token_bucket", allowed)
	m.Record(context.Background(), "user-1", "token_bucket", blocked)

	text := gatherText(t, m)

	if !strings.Contains(text, `golimiter_test_requests_total{algorithm="token_bucket",key="user-1"} 3`) {
		t.Errorf("requests_total not counted correctly:\n%s", text)
	}
	if !strings.Contains(text, `golimiter_test_blocked_total{algorithm="token_bucket",key="user-1"} 1`) {
		t.Errorf("blocked_total not counted correctly:\n%s", text)
	}
}

func TestRecord_NilResult(t *testing.T) {
	m := newTestMetrics(t)
	m.Record(context.Background(), "user-1", "token_bucket", nil) // must not panic
	text := gatherText(t, m)
	if strings.Contains(text, "requests_total") && strings.Contains(text, " 1\n") {
		// requests_total present but with 0 samples is fine
	}
}

func TestObserveDuration_RecordsHistogram(t *testing.T) {
	m := newTestMetrics(t)
	m.ObserveDuration("user-1", "gcra", true, 250*time.Microsecond)
	m.ObserveDuration("user-1", "gcra", false, 2*time.Millisecond)

	text := gatherText(t, m)
	if !strings.Contains(text, `golimiter_test_request_duration_seconds_bucket{algorithm="gcra",allowed="false",key="user-1",le="0.005"}`) {
		t.Errorf("duration histogram missing allowed=false sample:\n%s", text)
	}
	if !strings.Contains(text, `golimiter_test_request_duration_seconds_bucket{algorithm="gcra",allowed="true",key="user-1",le="0.005"}`) {
		t.Errorf("duration histogram missing allowed=true sample:\n%s", text)
	}
	if !strings.Contains(text, `golimiter_test_request_duration_seconds_sum{algorithm="gcra",allowed="false",key="user-1"} 0.002`) {
		t.Errorf("duration sum not recorded:\n%s", text)
	}
}

func TestWrap_RecordsPerKey(t *testing.T) {
	m := newTestMetrics(t)
	limiter, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(2, 2)),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer limiter.Close()

	wrapped := Wrap(limiter, m, WithAlgorithm("token_bucket"), WithKeyExtractor(golimiter.StaticKey("wrapped-key")))

	ctx := context.Background()
	r1, err := wrapped.Allow(ctx)
	if err != nil || !r1.Allowed {
		t.Fatalf("Allow #1 = %v, %v; want allowed", r1, err)
	}
	r2, err := wrapped.Allow(ctx)
	if err != nil || !r2.Allowed {
		t.Fatalf("Allow #2 = %v, %v; want allowed", r2, err)
	}
	r3, err := wrapped.Allow(ctx)
	if err != nil || r3.Allowed {
		t.Fatalf("Allow #3 = %v, %v; want blocked", r3, err)
	}

	text := gatherText(t, m)
	if !strings.Contains(text, `golimiter_test_requests_total{algorithm="token_bucket",key="wrapped-key"} 3`) {
		t.Errorf("wrapped requests_total = %q, want 3", text)
	}
	if !strings.Contains(text, `golimiter_test_blocked_total{algorithm="token_bucket",key="wrapped-key"} 1`) {
		t.Errorf("wrapped blocked_total, want 1")
	}
}

func TestWrap_KeyOverrideWins(t *testing.T) {
	m := newTestMetrics(t)
	limiter, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(10, 10)),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer limiter.Close()

	wrapped := Wrap(limiter, m, WithAlgorithm("token_bucket"))
	_, _ = wrapped.Allow(context.Background(), "override-key")

	text := gatherText(t, m)
	if !strings.Contains(text, `key="override-key"`) {
		t.Errorf("key override not used:\n%s", text)
	}
}

func TestWrap_Unwrap(t *testing.T) {
	m := newTestMetrics(t)
	limiter, err := golimiter.New(
		golimiter.WithAlgorithm(golimiter.NewTokenBucket(10, 10)),
		golimiter.WithCleanupInterval(0),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer limiter.Close()

	wrapped := Wrap(limiter, m)
	if wrapped.Unwrap() != limiter {
		t.Error("Unwrap did not return the original limiter")
	}
}

func TestCustomNamespaceAndLabels(t *testing.T) {
	m := New(
		WithNamespace("myapp"),
		WithSubsystem("ratelimit"),
		WithConstLabels(prometheus.Labels{"env": "prod"}),
	)
	m.Record(context.Background(), "k", "a", &golimiter.Result{Allowed: true, Limit: 1, Remaining: 0})

	text := gatherText(t, m)
	if !strings.Contains(text, `myapp_ratelimit_requests_total{algorithm="a",env="prod",key="k"} 1`) {
		t.Errorf("custom namespace/subsystem/labels not applied:\n%s", text)
	}
}
