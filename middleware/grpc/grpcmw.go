// Package grpcmw provides gRPC server interceptors for rate limiting.
//
// It wraps a golimiter.Limiter and applies it to incoming unary and
// streaming RPCs. By default the full method name (/pkg.Service/Method)
// is used as the rate limit key; override it with WithHeaderKey or
// WithKeyExtractor for per-client (API key, token, user) limiting.
//
// Quick start:
//
//	limiter, _ := golimiter.New(
//	    golimiter.WithAlgorithm(golimiter.NewTokenBucket(100, 200)),
//	)
//	mw := grpcmw.New(limiter, grpcmw.WithHeaderKey("x-api-key"))
//	s := grpc.NewServer(
//	    grpc.ChainUnaryInterceptor(mw.Unary()),
//	    grpc.ChainStreamInterceptor(mw.Stream()),
//	)
//
// Rejected RPCs return codes.ResourceExhausted with a RetryInfo
// status detail (and a grpc-retry-pushback-ms trailer) so clients
// honouring the gRPC retry semantics back off automatically.
package grpcmw

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/atop0914/golimiter"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

// Rate limit metadata keys (gRPC metadata keys are lower-case).
const (
	// MetadataLimit is the maximum number of requests allowed in the window.
	MetadataLimit = "x-ratelimit-limit"
	// MetadataRemaining is the number of requests remaining in the window.
	MetadataRemaining = "x-ratelimit-remaining"
	// MetadataReset is the Unix timestamp (seconds) when the window resets.
	MetadataReset = "x-ratelimit-reset"
	// MetadataRetryAfter is the number of seconds to wait before retrying.
	MetadataRetryAfter = "retry-after"
	// TrailerRetryPushbackMs is the gRPC-native retry pushback in milliseconds.
	// Clients honouring gRPC retry semantics read it from the trailer.
	TrailerRetryPushbackMs = "grpc-retry-pushback-ms"
)

// KeyExtractor extracts a rate limit key from the RPC context.
// fullMethod is the gRPC method name, e.g. "/greeter.Greeter/SayHello".
type KeyExtractor func(ctx context.Context, fullMethod string) string

// Interceptor is a gRPC rate limiting interceptor set.
// It is safe for concurrent use; create it once and reuse it.
type Interceptor struct {
	limiter *golimiter.Limiter
	keyFunc KeyExtractor
	opts    options
}

// options holds the configurable interceptor behaviour.
type options struct {
	keyFunc        KeyExtractor
	code           codes.Code
	denyHandler    func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, result *golimiter.Result) (interface{}, error)
	limitHeaders   bool
	retryAfter     bool
	failOpen       bool
	resultObserver func(ctx context.Context, result *golimiter.Result, d time.Duration)
}

// Option configures an Interceptor.
type Option func(*options)

// New creates a rate limiting interceptor set around the given limiter.
//
// By default the full method name is used as the rate limit key and
// rejected RPCs receive codes.ResourceExhausted with x-ratelimit-*
// metadata, a retry-after header and a grpc-retry-pushback-ms trailer.
// Override the key extraction with WithKeyExtractor or WithHeaderKey.
func New(limiter *golimiter.Limiter, opts ...Option) *Interceptor {
	o := options{
		code:         codes.ResourceExhausted,
		limitHeaders: true,
		retryAfter:   true,
	}
	for _, opt := range opts {
		opt(&o)
	}

	if o.keyFunc == nil {
		o.keyFunc = MethodKey
	}

	return &Interceptor{
		limiter: limiter,
		keyFunc: o.keyFunc,
		opts:    o,
	}
}

// WithKeyExtractor sets a custom key extraction function.
// It overrides any metadata/method based extractor.
func WithKeyExtractor(fn KeyExtractor) Option {
	return func(o *options) {
		o.keyFunc = fn
	}
}

// WithHeaderKey uses the value of the given gRPC metadata key as the
// rate limit key. Requests missing the header are rejected as invalid
// (or passed through when fail-open is enabled).
func WithHeaderKey(header string) Option {
	return func(o *options) {
		o.keyFunc = HeaderKey(header)
	}
}

// WithCode sets the status code for rejected requests.
// Defaults to codes.ResourceExhausted.
func WithCode(code codes.Code) Option {
	return func(o *options) {
		o.code = code
	}
}

// WithDenyHandler replaces the default ResourceExhausted rejection with
// a custom handler. The handler receives the rejection result (limit,
// remaining, retry-after) and returns the value/error for the client.
func WithDenyHandler(fn func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, result *golimiter.Result) (interface{}, error)) Option {
	return func(o *options) {
		o.denyHandler = fn
	}
}

// WithLimitHeaders enables or disables the x-ratelimit-* metadata on
// every response. Enabled by default.
func WithLimitHeaders(enabled bool) Option {
	return func(o *options) {
		o.limitHeaders = enabled
	}
}

// WithRetryAfter enables or disables the retry-after metadata and the
// grpc-retry-pushback-ms trailer on rejected requests. Enabled by default.
func WithRetryAfter(enabled bool) Option {
	return func(o *options) {
		o.retryAfter = enabled
	}
}

// WithFailOpen controls the behaviour when the limiter itself errors
// (e.g. store failure) or no key can be extracted. When true, the
// request passes through; when false (default) it is rejected.
func WithFailOpen(enabled bool) Option {
	return func(o *options) {
		o.failOpen = enabled
	}
}

// WithResultObserver registers a callback invoked after every successful
// rate limit check, for both allowed and rejected RPCs. It receives the
// RPC context (with the rate limit key and result available via
// KeyFromContext / ResultFromContext), the check result and the latency of
// the check itself. This is the hook used by observability integrations
// (metrics, tracing).
func WithResultObserver(fn func(ctx context.Context, result *golimiter.Result, d time.Duration)) Option {
	return func(o *options) {
		o.resultObserver = fn
	}
}

// MethodKey returns a KeyExtractor that uses the full method name as the
// rate limit key, e.g. "/greeter.Greeter/SayHello".
func MethodKey(ctx context.Context, fullMethod string) string {
	return fullMethod
}

// HeaderKey returns a KeyExtractor that reads the given metadata key.
// The header name is matched case-insensitively.
func HeaderKey(header string) KeyExtractor {
	return func(ctx context.Context, _ string) string {
		md, ok := metadata.FromIncomingContext(ctx)
		if !ok {
			return ""
		}
		vals := md.Get(header)
		if len(vals) == 0 {
			// metadata keys are lower-cased by gRPC; retry that way too.
			vals = md.Get(strings.ToLower(header))
		}
		if len(vals) == 0 {
			return ""
		}
		return vals[0]
	}
}

// Unary returns a grpc.UnaryServerInterceptor enforcing the rate limit.
func (i *Interceptor) Unary() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		key := i.keyFunc(ctx, info.FullMethod)
		if key == "" {
			if i.opts.failOpen {
				return handler(ctx, req)
			}
			return nil, status.Error(codes.InvalidArgument, "rate limit key missing")
		}

		checkStart := time.Now()
		result, err := i.limiter.Allow(ctx, key)
		if err != nil {
			if i.opts.failOpen {
				return handler(ctx, req)
			}
			return nil, status.Error(codes.Internal, "rate limiter unavailable")
		}

		// Expose the result and key to downstream handlers and observability
		// interceptors (metrics, tracing).
		ctx = context.WithValue(ctx, rateLimitResultCtx{}, result)
		ctx = context.WithValue(ctx, rateLimitKeyCtx{}, key)

		// Notify the observer (metrics/tracing hooks) for allowed AND rejected
		// RPCs, with the raw check latency.
		if i.opts.resultObserver != nil {
			i.opts.resultObserver(ctx, result, time.Since(checkStart))
		}

		if i.opts.limitHeaders {
			i.setLimitMetadata(ctx, result)
		}

		if !result.Allowed {
			if i.opts.retryAfter {
				i.setRetryAfter(ctx, result)
			}
			if i.opts.denyHandler != nil {
				return i.opts.denyHandler(ctx, req, info, result)
			}
			return nil, i.rejectionStatus(result).Err()
		}

		return handler(ctx, req)
	}
}

// Stream returns a grpc.StreamServerInterceptor enforcing the rate limit.
// The limit is checked once when the stream is opened; the same allowance
// covers the whole stream lifetime.
func (i *Interceptor) Stream() grpc.StreamServerInterceptor {
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ctx := ss.Context()
		key := i.keyFunc(ctx, info.FullMethod)
		if key == "" {
			if i.opts.failOpen {
				return handler(srv, ss)
			}
			return status.Error(codes.InvalidArgument, "rate limit key missing")
		}

		checkStart := time.Now()
		result, err := i.limiter.Allow(ctx, key)
		if err != nil {
			if i.opts.failOpen {
				return handler(srv, ss)
			}
			return status.Error(codes.Internal, "rate limiter unavailable")
		}

		// Expose the result and key to downstream handlers and
		// observability interceptors (metrics, tracing).
		ss = &wrappedServerStream{ServerStream: ss, ctx: context.WithValue(context.WithValue(ctx, rateLimitResultCtx{}, result), rateLimitKeyCtx{}, key)}

		// Notify the observer (metrics/tracing hooks) for allowed AND
		// rejected streams, with the raw check latency.
		if i.opts.resultObserver != nil {
			i.opts.resultObserver(ss.Context(), result, time.Since(checkStart))
		}

		if i.opts.limitHeaders {
			i.setLimitMetadata(ctx, result)
		}

		if !result.Allowed {
			if i.opts.retryAfter {
				i.setRetryAfter(ctx, result)
			}
			if i.opts.denyHandler != nil {
				// Stream rejection goes through the same custom handler
				// using a synthetic unary info.
				_, err := i.opts.denyHandler(ctx, nil, &grpc.UnaryServerInfo{FullMethod: info.FullMethod}, result)
				return err
			}
			return i.rejectionStatus(result).Err()
		}

		return handler(srv, ss)
	}
}

// setLimitMetadata attaches the x-ratelimit-* metadata to the response.
func (i *Interceptor) setLimitMetadata(ctx context.Context, result *golimiter.Result) {
	pairs := metadata.Pairs(
		MetadataLimit, strconv.FormatInt(result.Limit, 10),
		MetadataRemaining, strconv.FormatInt(result.Remaining, 10),
		MetadataReset, strconv.FormatInt(result.Reset.Unix(), 10),
	)
	_ = grpc.SetHeader(ctx, pairs)
}

// setRetryAfter attaches the retry-after metadata and the gRPC-native
// retry pushback trailer to a rejected response.
func (i *Interceptor) setRetryAfter(ctx context.Context, result *golimiter.Result) {
	secs := retryAfterSeconds(result)
	_ = grpc.SetHeader(ctx, metadata.Pairs(MetadataRetryAfter, strconv.FormatInt(secs, 10)))
	if secs > 0 {
		_ = grpc.SetTrailer(ctx, metadata.Pairs(TrailerRetryPushbackMs, strconv.FormatInt(secs*1000, 10)))
	}
}

// retryAfterSeconds returns the retry delay in whole seconds, rounded up.
func retryAfterSeconds(result *golimiter.Result) int64 {
	if result.RetryAfter <= 0 {
		return 0
	}
	return int64((result.RetryAfter + time.Second - 1) / time.Second)
}

// rejectionStatus builds the ResourceExhausted status for a rejected
// request, embedding a RetryInfo detail so gRPC-aware clients can read
// the retry delay programmatically.
func (i *Interceptor) rejectionStatus(result *golimiter.Result) *status.Status {
	st := status.New(i.opts.code, "rate limit exceeded")
	if result.RetryAfter > 0 {
		secs := int64(result.RetryAfter / time.Second)
		nanos := int32(result.RetryAfter % time.Second)
		if st, err := st.WithDetails(&errdetails.RetryInfo{
			RetryDelay: &durationpb.Duration{Seconds: secs, Nanos: nanos},
		}); err == nil {
			return st
		}
	}
	return st
}

// rateLimitResultCtx is the context key under which the rate limit result
// of the current RPC is exposed to handlers and observability
// interceptors (metrics, tracing).
type rateLimitResultCtx struct{}

// rateLimitKeyCtx is the context key under which the resolved rate limit
// key of the current RPC is exposed to handlers and observability
// interceptors (metrics, tracing).
type rateLimitKeyCtx struct{}

// KeyFromContext returns the rate limit key attached to the RPC context
// by the interceptor, or "" if absent.
func KeyFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(rateLimitKeyCtx{}).(string); ok {
		return v
	}
	return ""
}

// ResultFromContext returns the rate limit result attached to the RPC
// context by the interceptor. The second return value is false when the
// context was not produced by this interceptor (e.g. the RPC failed
// before the limiter ran, or fail-open bypassed the limiter).
func ResultFromContext(ctx context.Context) (*golimiter.Result, bool) {
	if v, ok := ctx.Value(rateLimitResultCtx{}).(*golimiter.Result); ok {
		return v, true
	}
	return nil, false
}

// wrappedServerStream injects a context carrying the rate limit result
// into a server stream.
type wrappedServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

// Context returns the wrapped context.
func (w *wrappedServerStream) Context() context.Context {
	return w.ctx
}
