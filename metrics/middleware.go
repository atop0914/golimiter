package metrics

import (
	"context"
	"net/http"
	"time"

	"github.com/atop0914/golimiter"
	grpcmw "github.com/atop0914/golimiter/middleware/grpc"
	httpmw "github.com/atop0914/golimiter/middleware/http"
)

// HTTPMiddlewareOption returns a middleware/http Option that records
// metrics for every request, both allowed and rejected. Pass it to
// middleware/http.New:
//
//	limiter, _ := golimiter.New(
//	    golimiter.WithAlgorithm(golimiter.NewTokenBucket(100, 200)),
//	)
//	m := metrics.New()
//	mw := httpmw.New(limiter, m.HTTPMiddlewareOption("token_bucket"))
//	http.Handle("/", mw.Handler(handler))
//	http.Handle("/metrics", m.Handler())
func (m *Metrics) HTTPMiddlewareOption(algorithm string) httpmw.Option {
	return httpmw.WithResultObserver(func(r *http.Request, result *golimiter.Result, d time.Duration) {
		key := httpmw.KeyFromContext(r.Context())
		m.Record(r.Context(), key, algorithm, result)
		m.ObserveDuration(key, algorithm, result.Allowed, d)
	})
}

// GRPCObserver returns a middleware/grpc Option that records metrics for
// every RPC, both allowed and rejected. Pass it to middleware/grpc.New:
//
//	limiter, _ := golimiter.New(
//	    golimiter.WithAlgorithm(golimiter.NewTokenBucket(100, 200)),
//	)
//	m := metrics.New()
//	rl := grpcmw.New(limiter, m.GRPCObserver("token_bucket"))
//	s := grpc.NewServer(
//	    grpc.ChainUnaryInterceptor(rl.Unary()),
//	    grpc.ChainStreamInterceptor(rl.Stream()),
//	)
func (m *Metrics) GRPCObserver(algorithm string) grpcmw.Option {
	return grpcmw.WithResultObserver(func(ctx context.Context, result *golimiter.Result, d time.Duration) {
		key := grpcmw.KeyFromContext(ctx)
		m.Record(ctx, key, algorithm, result)
		m.ObserveDuration(key, algorithm, result.Allowed, d)
	})
}
