package otel

import (
	"context"
	"net/http"
	"time"

	"github.com/atop0914/golimiter"
	grpcmw "github.com/atop0914/golimiter/middleware/grpc"
	httpmw "github.com/atop0914/golimiter/middleware/http"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// HTTPMiddlewareOption returns a middleware/http Option that emits a span
// per rate limited request, both allowed and rejected. The span carries
// the golimiter.* attributes (key, allowed, limit, remaining, retry_after).
//
//	limiter, _ := golimiter.New(
//	    golimiter.WithAlgorithm(golimiter.NewTokenBucket(100, 200)),
//	)
//	tracer := otel.New()
//	mw := httpmw.New(limiter, tracer.HTTPMiddlewareOption("token_bucket"))
//	http.Handle("/", mw.Handler(handler))
func (t *Tracer) HTTPMiddlewareOption(algorithm string) httpmw.Option {
	return httpmw.WithResultObserver(func(r *http.Request, result *golimiter.Result, d time.Duration) {
		_, span := t.tracer.Start(r.Context(), t.name+".http", trace.WithSpanKind(trace.SpanKindServer))
		defer span.End()

		key := httpmw.KeyFromContext(r.Context())
		setResultAttributes(span, key, algorithm, result, d)
	})
}

// GRPCObserver returns a middleware/grpc Option that emits a span per
// rate limited RPC, both allowed and rejected. The span carries the
// golimiter.* attributes.
//
//	limiter, _ := golimiter.New(
//	    golimiter.WithAlgorithm(golimiter.NewTokenBucket(100, 200)),
//	)
//	tracer := otel.New()
//	rl := grpcmw.New(limiter, tracer.GRPCObserver("token_bucket"))
//	s := grpc.NewServer(grpc.ChainUnaryInterceptor(rl.Unary()))
func (t *Tracer) GRPCObserver(algorithm string) grpcmw.Option {
	return grpcmw.WithResultObserver(func(ctx context.Context, result *golimiter.Result, d time.Duration) {
		ctx, span := t.tracer.Start(ctx, t.name+".grpc", trace.WithSpanKind(trace.SpanKindServer))
		defer span.End()

		key := grpcmw.KeyFromContext(ctx)
		setResultAttributes(span, key, algorithm, result, d)

		if result.Allowed {
			span.SetStatus(codes.Ok, "")
		} else {
			// A rejected RPC surfaces to the client as an error status;
			// mark the span accordingly so dashboards can aggregate on it.
			span.SetStatus(codes.Error, "rate limit exceeded")
		}
	})
}
