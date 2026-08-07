// Package httpmw provides a net/http middleware for rate limiting.
//
// It wraps a golimiter.Limiter and applies it to incoming HTTP requests,
// emitting standard X-RateLimit-* headers and responding with
// 429 Too Many Requests (plus Retry-After) when the limit is exceeded.
//
// Quick start:
//
//	limiter, _ := golimiter.New(
//	    golimiter.WithAlgorithm(golimiter.NewTokenBucket(10, 20)),
//	)
//	mw := httpmw.New(limiter, httpmw.WithIPKey())
//	http.Handle("/", mw.Handler(http.HandlerFunc(handler)))
package httpmw

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/atop0914/golimiter"
)

// Standard rate limit response headers.
const (
	// HeaderLimit is the maximum number of requests allowed in the window.
	HeaderLimit = "X-RateLimit-Limit"
	// HeaderRemaining is the number of requests remaining in the window.
	HeaderRemaining = "X-RateLimit-Remaining"
	// HeaderReset is the Unix timestamp when the window resets.
	HeaderReset = "X-RateLimit-Reset"
	// HeaderRetryAfter is the number of seconds to wait before retrying.
	HeaderRetryAfter = "Retry-After"
)

const defaultStatusCode = http.StatusTooManyRequests

// KeyExtractor extracts a rate limit key from an HTTP request.
type KeyExtractor func(r *http.Request) string

// Middleware is an HTTP rate limiting middleware.
// It is safe for concurrent use; create it once and reuse it.
type Middleware struct {
	limiter *golimiter.Limiter
	keyFunc KeyExtractor
	opts    options
}

// options holds the configurable middleware behaviour.
type options struct {
	statusCode     int
	keyFunc        KeyExtractor
	denyHandler    func(w http.ResponseWriter, r *http.Request, result *golimiter.Result)
	limitHeaders   bool
	retryAfter     bool
	trustForwarded bool
	failOpen       bool
	resultObserver func(r *http.Request, result *golimiter.Result, d time.Duration)
}

// Option configures a Middleware.
type Option func(*options)

// New creates a rate limiting middleware around the given limiter.
//
// By default the client IP (from RemoteAddr) is used as the rate limit
// key, X-RateLimit-* headers are emitted, and rejected requests receive
// a 429 response with a Retry-After header. Override the key extraction
// with WithKeyExtractor, WithIPKey or WithHeaderKey.
func New(limiter *golimiter.Limiter, opts ...Option) *Middleware {
	o := options{
		statusCode:   defaultStatusCode,
		limitHeaders: true,
		retryAfter:   true,
	}
	for _, opt := range opts {
		opt(&o)
	}

	// A key extractor set explicitly through WithKeyExtractor,
	// WithIPKey or WithHeaderKey takes precedence; otherwise the
	// client IP is used.
	if o.keyFunc == nil {
		o.keyFunc = IPKey(o.trustForwarded)
	}

	m := &Middleware{
		limiter: limiter,
		keyFunc: o.keyFunc,
		opts:    o,
	}

	if m.opts.denyHandler == nil {
		m.opts.denyHandler = defaultDenyHandler(m.opts.statusCode)
	}
	return m
}

// WithKeyExtractor sets a custom key extraction function.
// It overrides any IP/header based extractor.
func WithKeyExtractor(fn KeyExtractor) Option {
	return func(o *options) {
		o.keyFunc = fn
	}
}

// WithIPKey uses the client IP as the rate limit key.
// If trustForwarded is true, the X-Forwarded-For / X-Real-IP headers
// are honored before falling back to RemoteAddr.
func WithIPKey(trustForwarded ...bool) Option {
	return func(o *options) {
		trust := false
		if len(trustForwarded) > 0 {
			trust = trustForwarded[0]
		}
		o.keyFunc = IPKey(trust)
	}
}

// WithHeaderKey uses the value of the given HTTP header as the rate limit key.
// Requests missing the header are rejected as invalid (or passed through
// when fail-open is enabled).
func WithHeaderKey(header string) Option {
	return func(o *options) {
		o.keyFunc = HeaderKey(header)
	}
}

// WithStatusCode sets the HTTP status code for rejected requests.
// Defaults to 429 Too Many Requests.
func WithStatusCode(code int) Option {
	return func(o *options) {
		o.statusCode = code
	}
}

// WithDenyHandler replaces the default 429 response with a custom handler.
// The handler receives the rejection result (limit, remaining, retry-after).
func WithDenyHandler(fn func(w http.ResponseWriter, r *http.Request, result *golimiter.Result)) Option {
	return func(o *options) {
		o.denyHandler = fn
	}
}

// WithLimitHeaders enables or disables the X-RateLimit-* response headers.
// Enabled by default.
func WithLimitHeaders(enabled bool) Option {
	return func(o *options) {
		o.limitHeaders = enabled
	}
}

// WithRetryAfter enables or disables the Retry-After header on rejections.
// Enabled by default.
func WithRetryAfter(enabled bool) Option {
	return func(o *options) {
		o.retryAfter = enabled
	}
}

// WithResultObserver registers a callback invoked after every successful
// rate limit check, for both allowed and rejected requests. It receives
// the request (with the rate limit key and result available via
// KeyFromContext / ResultFromContext), the check result and the latency of
// the check itself. This is the hook used by observability integrations
// (metrics, tracing).
func WithResultObserver(fn func(r *http.Request, result *golimiter.Result, d time.Duration)) Option {
	return func(o *options) {
		o.resultObserver = fn
	}
}

// WithFailOpen controls the behaviour when the limiter itself returns an
// error (e.g. an empty key). With fail-open the request passes through;
// with fail-closed (the default) it gets a 500 response.
func WithFailOpen(enabled bool) Option {
	return func(o *options) {
		o.failOpen = enabled
	}
}

// Handler wraps next with the rate limiting middleware.
func (m *Middleware) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.serveHTTP(w, r, next)
	})
}

// Middleware is an alias for Handler, matching the signature expected by
// chi and other router libraries.
func (m *Middleware) Middleware(next http.Handler) http.Handler {
	return m.Handler(next)
}

func (m *Middleware) serveHTTP(w http.ResponseWriter, r *http.Request, next http.Handler) {
	key := m.keyFunc(r)
	// Expose the resolved key to downstream handlers and custom deny handlers.
	r = r.WithContext(context.WithValue(r.Context(), rateLimitKeyCtx{}, key))

	// An empty key means the extractor could not resolve one (e.g. a
	// missing required header). Treat it as a limiter failure: fail
	// closed with 500, or pass through when fail-open is enabled.
	if key == "" {
		if m.opts.failOpen {
			next.ServeHTTP(w, r)
			return
		}
		http.Error(w, "rate limiter unavailable", http.StatusInternalServerError)
		return
	}

	checkStart := time.Now()
	result, err := m.limiter.Allow(r.Context(), key)
	if err != nil {
		if m.opts.failOpen {
			next.ServeHTTP(w, r)
			return
		}
		http.Error(w, "rate limiter unavailable", http.StatusInternalServerError)
		return
	}

	// Expose the result to downstream handlers, observability middleware
	// (metrics, tracing) and custom deny handlers.
	r = r.WithContext(context.WithValue(r.Context(), rateLimitResultCtx{}, result))

	// Notify the observer (metrics/tracing hooks) for allowed AND rejected
	// requests, with the raw check latency.
	if m.opts.resultObserver != nil {
		m.opts.resultObserver(r, result, time.Since(checkStart))
	}

	if m.opts.limitHeaders {
		setLimitHeaders(w, result)
	}

	if !result.Allowed {
		if m.opts.retryAfter {
			secs := int64(result.RetryAfter / time.Second)
			if result.RetryAfter%time.Second != 0 {
				secs++ // round up
			}
			if secs < 1 {
				secs = 1
			}
			w.Header().Set(HeaderRetryAfter, strconv.FormatInt(secs, 10))
		}
		m.opts.denyHandler(w, r, result)
		return
	}

	next.ServeHTTP(w, r)
}

// setLimitHeaders writes the X-RateLimit-* headers.
func setLimitHeaders(w http.ResponseWriter, result *golimiter.Result) {
	h := w.Header()
	h.Set(HeaderLimit, strconv.FormatInt(result.Limit, 10))
	if result.Remaining < 0 {
		h.Set(HeaderRemaining, "0")
	} else {
		h.Set(HeaderRemaining, strconv.FormatInt(result.Remaining, 10))
	}
	if !result.Reset.IsZero() {
		h.Set(HeaderReset, strconv.FormatInt(result.Reset.Unix(), 10))
	}
}

// defaultDenyHandler writes the standard 429 response body.
func defaultDenyHandler(statusCode int) func(w http.ResponseWriter, r *http.Request, result *golimiter.Result) {
	return func(w http.ResponseWriter, r *http.Request, result *golimiter.Result) {
		w.WriteHeader(statusCode)
		_, _ = fmt.Fprintf(w, "rate limit exceeded: retry after %s\n", result.RetryAfter.Round(time.Millisecond))
	}
}

// IPKey returns a KeyExtractor that uses the client IP address.
// When trustForwarded is true, X-Forwarded-For and X-Real-IP are honored.
func IPKey(trustForwarded bool) KeyExtractor {
	return func(r *http.Request) string {
		if trustForwarded {
			if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
				if ip := firstIP(xff); ip != "" {
					return ip
				}
			}
			if xr := r.Header.Get("X-Real-IP"); xr != "" {
				return xr
			}
		}
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			return r.RemoteAddr
		}
		return host
	}
}

// firstIP returns the left-most (client) IP from an X-Forwarded-For value.
func firstIP(xff string) string {
	if i := strings.IndexByte(xff, ','); i >= 0 {
		xff = xff[:i]
	}
	return strings.TrimSpace(xff)
}

// HeaderKey returns a KeyExtractor that reads a request header value.
func HeaderKey(header string) KeyExtractor {
	return func(r *http.Request) string {
		return r.Header.Get(header)
	}
}

// PathKey returns a KeyExtractor that uses the request path.
func PathKey() KeyExtractor {
	return func(r *http.Request) string {
		return r.URL.Path
	}
}

// rateLimitKeyCtx is the context key under which the resolved rate limit
// key is exposed to downstream handlers.
type rateLimitKeyCtx struct{}

// rateLimitResultCtx is the context key under which the rate limit result
// of the current request is exposed to downstream handlers and
// observability middleware (metrics, tracing).
type rateLimitResultCtx struct{}

// KeyFromContext returns the rate limit key attached to the request context
// by the middleware, or "" if absent.
func KeyFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(rateLimitKeyCtx{}).(string); ok {
		return v
	}
	return ""
}

// ResultFromContext returns the rate limit result attached to the request
// context by the middleware. The second return value is false when the
// context was not produced by this middleware (e.g. the request failed
// before the limiter ran, or fail-open bypassed the limiter).
func ResultFromContext(ctx context.Context) (*golimiter.Result, bool) {
	if v, ok := ctx.Value(rateLimitResultCtx{}).(*golimiter.Result); ok {
		return v, true
	}
	return nil, false
}
