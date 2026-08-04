// Package ginmw provides a Gin middleware for rate limiting.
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
//	r := gin.New()
//	r.Use(ginmw.New(limiter, ginmw.WithIPKey()))
//	r.GET("/api", handler)
package ginmw

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/atop0914/golimiter"
	"github.com/gin-gonic/gin"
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

// KeyExtractor extracts a rate limit key from a Gin request context.
type KeyExtractor func(c *gin.Context) string

// Middleware is a Gin rate limiting middleware.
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
	denyHandler    func(c *gin.Context, result *golimiter.Result)
	limitHeaders   bool
	retryAfter     bool
	trustForwarded bool
	failOpen       bool
}

// Option configures a Middleware.
type Option func(*options)

// New creates a Gin rate limiting middleware around the given limiter.
//
// By default the client IP (honouring gin's trusted proxies) is used as the
// rate limit key, X-RateLimit-* headers are emitted, and rejected requests
// receive a 429 response with a Retry-After header. Override the key
// extraction with WithKeyExtractor, WithIPKey or WithHeaderKey.
func New(limiter *golimiter.Limiter, opts ...Option) gin.HandlerFunc {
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
// are honoured before falling back to the IP reported by gin.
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
func WithDenyHandler(fn func(c *gin.Context, result *golimiter.Result)) Option {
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

// handle implements gin.HandlerFunc.
func (m *Middleware) handle(c *gin.Context) {
	key := m.keyFunc(c)
	// Expose the resolved key to downstream handlers and deny handlers.
	c.Set(keyCtxKey{}, key)

	// An empty key means the extractor could not resolve one. Treat it as
	// a limiter failure: fail closed with 500, or pass through when
	// fail-open is enabled.
	if key == "" {
		if m.opts.failOpen {
			c.Next()
			return
		}
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "rate limiter unavailable"})
		return
	}

	result, err := m.limiter.Allow(c.Request.Context(), key)
	if err != nil {
		if m.opts.failOpen {
			c.Next()
			return
		}
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "rate limiter unavailable"})
		return
	}

	if m.opts.limitHeaders {
		setLimitHeaders(c, result)
	}

	if !result.Allowed {
		if m.opts.retryAfter {
			c.Header(HeaderRetryAfter, strconv.FormatInt(retryAfterSeconds(result), 10))
		}
		m.opts.denyHandler(c, result)
		c.Abort()
		return
	}

	c.Next()
}

// setLimitHeaders writes the X-RateLimit-* headers.
func setLimitHeaders(c *gin.Context, result *golimiter.Result) {
	c.Header(HeaderLimit, strconv.FormatInt(result.Limit, 10))
	if result.Remaining < 0 {
		c.Header(HeaderRemaining, "0")
	} else {
		c.Header(HeaderRemaining, strconv.FormatInt(result.Remaining, 10))
	}
	if !result.Reset.IsZero() {
		c.Header(HeaderReset, strconv.FormatInt(result.Reset.Unix(), 10))
	}
}

// defaultDenyHandler writes the standard 429 response body.
func defaultDenyHandler(statusCode int) func(c *gin.Context, result *golimiter.Result) {
	return func(c *gin.Context, result *golimiter.Result) {
		c.String(statusCode, "rate limit exceeded: retry after %s\n",
			result.RetryAfter.Round(time.Millisecond))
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
// before falling back to the IP reported by gin.
func IPKey(trustForwarded bool) KeyExtractor {
	return func(c *gin.Context) string {
		if trustForwarded {
			if xff := c.GetHeader("X-Forwarded-For"); xff != "" {
				if ip := firstIP(xff); ip != "" {
					return ip
				}
			}
			if xr := c.GetHeader("X-Real-IP"); xr != "" {
				return xr
			}
		}
		return c.ClientIP()
	}
}

// HeaderKey returns a KeyExtractor that reads a request header value.
func HeaderKey(header string) KeyExtractor {
	return func(c *gin.Context) string {
		return c.GetHeader(header)
	}
}

// PathKey returns a KeyExtractor that uses the request path.
func PathKey() KeyExtractor {
	return func(c *gin.Context) string {
		return c.Request.URL.Path
	}
}

// firstIP returns the left-most (client) IP from an X-Forwarded-For value.
func firstIP(xff string) string {
	if i := strings.IndexByte(xff, ','); i >= 0 {
		xff = xff[:i]
	}
	return strings.TrimSpace(xff)
}

// keyCtxKey is the gin context key under which the resolved rate limit key
// is exposed to downstream handlers.
type keyCtxKey struct{}

// KeyFromContext returns the rate limit key attached to the gin context by
// the middleware, or "" if absent.
func KeyFromContext(c *gin.Context) string {
	if v, ok := c.Get(keyCtxKey{}); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}
