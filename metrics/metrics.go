// Package metrics provides Prometheus instrumentation for golimiter.
//
// It is an optional extension living in its own nested module so the core
// golimiter package stays free of external dependencies. Import it only
// when you need Prometheus metrics:
//
//	m := metrics.New()
//	limiter, _ := golimiter.New(golimiter.WithAlgorithm(golimiter.NewTokenBucket(100, 200)))
//	wrapped := metrics.Wrap(limiter, m, metrics.WithAlgorithm("token_bucket"))
//	result, _ := wrapped.Allow(ctx, "user-123")
//	http.Handle("/metrics", m.Handler())
//
// Exported metric families (namespace "golimiter" by default):
//
//	golimiter_requests_total{key, algorithm}
//	golimiter_blocked_total{key, algorithm}
//	golimiter_request_duration_seconds{key, algorithm, allowed}
package metrics

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/atop0914/golimiter"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// DefaultNamespace is the prefix applied to every metric family.
const DefaultNamespace = "golimiter"

// Metric family names (without the namespace prefix).
const (
	MetricRequests = "requests_total"
	MetricBlocked  = "blocked_total"
	MetricDuration = "request_duration_seconds"
)

// defaultHistogramBuckets covers typical rate limit check latencies from
// microseconds to a few milliseconds.
var defaultHistogramBuckets = []float64{
	0.000005, 0.00001, 0.000025, 0.00005, 0.0001,
	0.00025, 0.0005, 0.001, 0.0025, 0.005, 0.01,
}

// Metrics collects Prometheus metrics for a rate limiter.
// It is safe for concurrent use.
type Metrics struct {
	registry *prometheus.Registry

	requests *prometheus.CounterVec
	blocked  *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

// options configures a Metrics instance.
type options struct {
	namespace   string
	subsystem   string
	constLabels prometheus.Labels
	buckets     []float64
}

// Option configures a Metrics instance.
type Option func(*options)

// WithNamespace overrides the metric namespace prefix (default "golimiter").
func WithNamespace(ns string) Option {
	return func(o *options) { o.namespace = ns }
}

// WithSubsystem adds a subsystem segment between namespace and metric name.
func WithSubsystem(ss string) Option {
	return func(o *options) { o.subsystem = ss }
}

// WithConstLabels attaches constant labels to every metric family.
func WithConstLabels(labels prometheus.Labels) Option {
	return func(o *options) { o.constLabels = labels }
}

// WithHistogramBuckets overrides the duration histogram bucket boundaries
// (in seconds). Defaults target sub-millisecond rate limit checks.
func WithHistogramBuckets(buckets []float64) Option {
	return func(o *options) { o.buckets = buckets }
}

// New creates a Metrics instance with its own Prometheus registry.
func New(opts ...Option) *Metrics {
	o := options{
		namespace: DefaultNamespace,
		buckets:   defaultHistogramBuckets,
	}
	for _, opt := range opts {
		opt(&o)
	}

	m := &Metrics{registry: prometheus.NewRegistry()}

	m.requests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace:   o.namespace,
		Subsystem:   o.subsystem,
		Name:        MetricRequests,
		Help:        "Total number of rate limit checks performed.",
		ConstLabels: o.constLabels,
	}, []string{"key", "algorithm"})

	m.blocked = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace:   o.namespace,
		Subsystem:   o.subsystem,
		Name:        MetricBlocked,
		Help:        "Total number of rate limit checks that were rejected.",
		ConstLabels: o.constLabels,
	}, []string{"key", "algorithm"})

	m.duration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace:   o.namespace,
		Subsystem:   o.subsystem,
		Name:        MetricDuration,
		Help:        "Latency of rate limit checks in seconds.",
		ConstLabels: o.constLabels,
		Buckets:     o.buckets,
	}, []string{"key", "algorithm", "allowed"})

	m.registry.MustRegister(m.requests, m.blocked, m.duration)
	return m
}

// Record counts a single rate limit check outcome.
// It increments requests_total for every check and blocked_total when the
// check was rejected. Use it from OnAllowed/OnRejected callbacks, custom
// middleware, or the Wrap/HTTP/gRPC helpers in this package.
func (m *Metrics) Record(ctx context.Context, key, algorithm string, result *golimiter.Result) {
	if result == nil {
		return
	}
	_ = ctx
	m.requests.WithLabelValues(key, algorithm).Inc()
	if !result.Allowed {
		m.blocked.WithLabelValues(key, algorithm).Inc()
	}
}

// ObserveDuration records the latency of a rate limit check.
func (m *Metrics) ObserveDuration(key, algorithm string, allowed bool, d time.Duration) {
	m.duration.WithLabelValues(key, algorithm, strconv.FormatBool(allowed)).Observe(d.Seconds())
}

// Handler returns an HTTP handler exposing the metrics in Prometheus text
// format. Mount it at /metrics.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

// Registry returns the underlying Prometheus registry, e.g. to merge into
// an existing registry via prometheus.Gatherers.
func (m *Metrics) Registry() *prometheus.Registry {
	return m.registry
}
