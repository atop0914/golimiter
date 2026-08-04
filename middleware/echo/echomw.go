// Package echomw provides an Echo middleware for rate limiting.
//
// It wraps a golimiter.Limiter and applies it to incoming requests,
// emitting standard X-RateLimit-* headers and responding with
// 429 Too Many Requests (plus Retry-After) when the limit is exceeded.
//
// Quick start:
//
//	limiter, _ := golimiter.New(
//	    golimiter.WithAlgorithm(golimiter.NewTokenBucket(10, 20)),
//	)
//	e := echo.New()
//	e.Use(echomw.New(limiter, echomw.WithIPKey()))
package echomw

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/atop0914/golimiter"
	"github.com/labstack/echo/v4"
)

// Standard rate limit response headers (shared with the http middleware).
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

// KeyExtractor extracts a rate limit key from an Echo request context.
type KeyExtractor func(c echo.Context) string

// Middleware is an Echo rate limiting middleware.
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
	denyHandler    func(c echo.Context, result *golimiter.Result)
	limitHeaders   bool
	retryAfter     bool
	trustForwarded bool
	failOpen       bool
}

// Option configures a Middleware.
type Option func(*options)

// New creates an Echo rate limiting middleware around the given limiter.
//
// By default the client IP (honouring echo's trusted proxy settings) is used
// as the rate limit key, X-RateLimit-* headers are emitted, and rejected
// requests receive a 429 response with a Retry-After header. Override the
// key extraction with WithKeyExtractor, WithIPKey or WithHeaderKey.
func New(limiter *golimiter.Limiter, opts ...Option) echo.MiddlewareFunc {
	o := options{
		statusCode:   defaultStatusCode,
		limitHeaders: true,
		retryAfter:   true,
	}
	for _, opt := range opts {
		opt(&o)
	}

	// A key extractor set explicitly takes precedence; otherwise the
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
	return m.handle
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
// are honoured before falling back to the IP reported by echo.
func WithIPKey(trustForwarded ...bool) Option {
	return func(o *options) {
		trust := false
		if len(trustForwarded) > 0 {
			trust = trustForwarded[0]
		}
		o.trustForwarded = trust
		o.keyFunc = IPKey(trust)
	}
}

// WithHeaderKey uses the value of the given request header as the rate limit
// key. Requests missing the header are rejected as invalid (or passed
// through when fail-open is enabled).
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
func WithDenyHandler(fn func(c echo.Context, result *golimiter.Result)) Option {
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

// WithFailOpen controls the behaviour when the limiter itself returns an
// error (e.g. an empty key). With fail-open the request passes through;
// with fail-closed (the default) it gets a 500 response.
func WithFailOpen(enabled bool) Option {
	return func(o *options) {
		o.failOpen = enabled
	}
}

// handle returns the echo middleware function.
func (m *Middleware) handle(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		key := m.keyFunc(c)
		// Expose the resolved key to downstream handlers and deny handlers.
		c.Set(keyCtxKey, key)

		// An empty key means the extractor could not resolve one. Treat it
		// as a limiter failure: fail closed with 500, or pass through when
		// fail-open is enabled.
		if key == "" {
			if m.opts.failOpen {
				return next(c)
			}
			return c.String(http.StatusInternalServerError, "rate limiter unavailable\n")
		}

		result, err := m.limiter.Allow(c.Request().Context(), key)
		if err != nil {
			if m.opts.failOpen {
				return next(c)
			}
			return c.String(http.StatusInternalServerError, "rate limiter unavailable\n")
		}

		if m.opts.limitHeaders {
			setLimitHeaders(c, result)
		}

		if !result.Allowed {
			if m.opts.retryAfter {
				c.Response().Header().Set(HeaderRetryAfter, strconv.FormatInt(retryAfterSeconds(result), 10))
			}
			m.opts.denyHandler(c, result)
			return nil
		}

		return next(c)
	}
}

// setLimitHeaders writes the X-RateLimit-* headers.
func setLimitHeaders(c echo.Context, result *golimiter.Result) {
	h := c.Response().Header()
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
func defaultDenyHandler(statusCode int) func(c echo.Context, result *golimiter.Result) {
	return func(c echo.Context, result *golimiter.Result) {
		_ = c.String(statusCode, "rate limit exceeded: retry after "+result.RetryAfter.Round(time.Millisecond).String()+"\n")
	}
}

// retryAfterSeconds rounds the retry-after duration up to whole seconds.
func retryAfterSeconds(result *golimiter.Result) int64 {
	secs := int64(result.RetryAfter / time.Second)
	if result.RetryAfter%time.Second != 0 {
		secs++ // round up
	}
	if secs < 1 {
		secs = 1
	}
	return secs
}

// IPKey returns a KeyExtractor that uses the client IP address.
// When trustForwarded is true, X-Forwarded-For and X-Real-IP are honoured
// before falling back to the IP reported by echo.
func IPKey(trustForwarded bool) KeyExtractor {
	return func(c echo.Context) string {
		if trustForwarded {
			if xff := c.Request().Header.Get("X-Forwarded-For"); xff != "" {
				if ip := firstIP(xff); ip != "" {
					return ip
				}
			}
			if xr := c.Request().Header.Get("X-Real-IP"); xr != "" {
				return xr
			}
		}
		return c.RealIP()
	}
}

// HeaderKey returns a KeyExtractor that reads a request header value.
func HeaderKey(header string) KeyExtractor {
	return func(c echo.Context) string {
		return c.Request().Header.Get(header)
	}
}

// PathKey returns a KeyExtractor that uses the request path.
func PathKey() KeyExtractor {
	return func(c echo.Context) string {
		return c.Request().URL.Path
	}
}

// firstIP returns the left-most (client) IP from an X-Forwarded-For value.
func firstIP(xff string) string {
	if i := strings.IndexByte(xff, ','); i >= 0 {
		xff = xff[:i]
	}
	return strings.TrimSpace(xff)
}

// keyCtxKey is the echo context key under which the resolved rate limit key
// is exposed to downstream handlers.
const keyCtxKey = "golimiter.ratelimit.key"

// KeyFromContext returns the rate limit key attached to the echo context by
// the middleware, or "" if absent.
func KeyFromContext(c echo.Context) string {
	if v, ok := c.Get(keyCtxKey).(string); ok {
		return v
	}
	return ""
}
