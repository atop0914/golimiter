# GoLimiter

[![Go Reference](https://pkg.go.dev/badge/github.com/atop0914/golimiter.svg)](https://pkg.go.dev/github.com/atop0914/golimiter)
[![CI](https://github.com/atop0914/golimiter/actions/workflows/ci.yml/badge.svg)](https://github.com/atop0914/golimiter/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/atop0914/golimiter)](https://goreportcard.com/report/github.com/atop0914/golimiter)

Comprehensive rate limiting library for Go. One package, multiple algorithms, multiple backends.

## Why GoLimiter?

The Go rate limiter ecosystem is fragmented:

| Library | Algorithms | Backends | Middleware | Generic |
|---------|-----------|----------|-----------|---------|
| juju/ratelimit | Token Bucket | Memory | ❌ | ✅ |
| tollbooth | Token Bucket | Memory | HTTP | ❌ |
| ulule/limiter | GCRA | Memory/Redis | HTTP | ❌ |
| throttled | GCRA | Memory/Redis | HTTP | ❌ |
| **GoLimiter** | **5+** | **Memory/Redis** | **HTTP/gRPC** | **✅** |

**GoLimiter** unifies multiple algorithms and storage backends behind a clean, composable API.

## Features

- **5 Algorithms**: Token Bucket, Sliding Window Log, Sliding Window Counter, Leaky Bucket, GCRA
- **Unified Store Interface**: In-memory (included), Redis (optional), or bring your own
- **HTTP Middleware**: net/http, gin, echo, fiber adapters
- **gRPC Interceptors**: Unary and streaming interceptors
- **Per-Key Rate Limiting**: Automatic cleanup of expired keys
- **Dynamic Configuration**: Hot-reload `SetRate`/`SetBurst` + per-key rule overrides (glob patterns, TTL)
- **Rate Limit Headers**: X-RateLimit-Limit, X-RateLimit-Remaining, X-RateLimit-Reset, Retry-After
- **Observability**: Prometheus metrics, OpenTelemetry tracing
- **Zero Dependencies**: Core package has no external dependencies

## Installation

GoLimiter requires Go 1.25 or later.

```bash
# Core package: all algorithms + in-memory store + HTTP middleware
go get github.com/atop0914/golimiter@v1.0.0

# Optional submodules
go get github.com/atop0914/golimiter/store/redis@v1.0.0        # Redis backend
go get github.com/atop0914/golimiter/metrics@v1.0.0            # Prometheus metrics
go get github.com/atop0914/golimiter/otel@v1.0.0               # OpenTelemetry tracing
go get github.com/atop0914/golimiter/middleware/gin@v1.0.0     # Gin adapter
go get github.com/atop0914/golimiter/middleware/echo@v1.0.0    # Echo adapter
go get github.com/atop0914/golimiter/middleware/fiber@v1.0.0   # Fiber adapter
go get github.com/atop0914/golimiter/middleware/grpc@v1.0.0    # gRPC interceptors
```

Import the root package as `golimiter`:

```go
import "github.com/atop0914/golimiter"
```

## Quick Start

```go
package main

import (
    "context"
    "fmt"
    "time"

    "github.com/atop0914/golimiter"
)

func main() {
    // Create a rate limiter: 10 requests/sec, burst of 20
    limiter, _ := golimiter.New(
        golimiter.WithAlgorithm(golimiter.NewTokenBucket(10, 20)),
    )
    defer limiter.Close()

    ctx := context.Background()

    // Check if a request is allowed
    result, _ := limiter.Allow(ctx, "user-123")
    fmt.Printf("Allowed: %v, Remaining: %d\n", result.Allowed, result.Remaining)
}
```

## Complete Example (dynamic configuration)

A full, runnable program combining per-key rules, hot reload and TTL expiry
(mirrors `examples/dynamic-config`):

```go
package main

import (
    "context"
    "fmt"
    "time"

    "github.com/atop0914/golimiter"
)

func main() {
    // Base quota: 5 req/s, burst 5, in-memory store.
    limiter, _ := golimiter.New(
        golimiter.WithAlgorithm(golimiter.NewTokenBucket(5, 5)),
        golimiter.WithStore(golimiter.NewMemoryStore()),
    )
    defer limiter.Close()

    // VIP users get 100 req/s (never expires); promo users get a
    // temporary 50 req/s boost that expires after 2 minutes.
    rules := golimiter.NewRuleRegistry()
    rules.Set(golimiter.Rule{Pattern: "vip:*", Rate: 100, Burst: 200})
    rules.Set(golimiter.Rule{Pattern: "promo:*", Rate: 50, Burst: 50,
        TTL: 2 * time.Minute})
    limiter.SetRules(rules)

    ctx := context.Background()

    // During a traffic surge, raise the global limit at runtime.
    // No rebuild, no state reset; new capacity applies on the next
    // refill (or immediately after Reset).
    limiter.SetRate(50)
    limiter.SetBurst(100)

    // VIP key hits its own rule: 100 req/s.
    r, _ := limiter.Allow(ctx, "vip:42")
    fmt.Printf("vip:42 -> allowed=%v limit=%d remaining=%d\n",
        r.Allowed, r.Limit, r.Remaining)

    // Invalid updates are rejected, leaving the config untouched.
    if err := limiter.SetRate(0); err != nil {
        fmt.Println("SetRate(0) rejected:", err) // golimiter.ErrInvalidConfig
    }
}
```

More runnable examples live under `examples/`:

| Example | Demonstrates |
|---------|--------------|
| `examples/basic` | Simplest token bucket usage, reset and refill |
| `examples/algorithms` | All five algorithms behind one interface |
| `examples/perkey` | Per-user limiting with custom key extractor + callbacks |
| `examples/dynamic-config` | Per-key rules, hot reload, rule TTL expiry |
| `examples/hot-reload` | Ops-style quota changes, Limit/Remaining at runtime |

Run any example with `go run ./examples/<name>`.

## HTTP Middleware

The `middleware/http` package provides a drop-in `net/http` middleware with
standard rate limit response headers.

```go
import (
    "net/http"

    "github.com/atop0914/golimiter"
    httpmw "github.com/atop0914/golimiter/middleware/http"
)

func main() {
    // 100 requests/sec, burst of 200
    limiter, _ := golimiter.New(
        golimiter.WithAlgorithm(golimiter.NewTokenBucket(100, 200)),
    )
    defer limiter.Close()

    // Key by client IP, emit X-RateLimit-* headers, 429 + Retry-After on reject
    mw := httpmw.New(limiter, httpmw.WithIPKey())

    mux := http.NewServeMux()
    mux.HandleFunc("/api/", handler)

    http.ListenAndServe(":8080", mw.Handler(mux))
}
```

### Options

| Option | Description |
|--------|-------------|
| `WithIPKey(trustForwarded ...bool)` | Key by client IP; optionally trust `X-Forwarded-For` / `X-Real-IP` |
| `WithHeaderKey(header string)` | Key by a request header (e.g. `X-API-Key`) |
| `WithKeyExtractor(fn)` | Custom key extraction from `*http.Request` (e.g. per-tenant) |
| `WithStatusCode(code)` | Status code for rejections (default `429`) |
| `WithDenyHandler(fn)` | Custom rejection response, receives the `golimiter.Result` |
| `WithLimitHeaders(bool)` | Enable/disable `X-RateLimit-*` headers (default on) |
| `WithRetryAfter(bool)` | Enable/disable `Retry-After` on rejections (default on) |
| `WithFailOpen(bool)` | Pass through when the limiter errors (default fail-closed 500) |

Per-API-key limiting:

```go
mw := httpmw.New(limiter, httpmw.WithHeaderKey("X-API-Key"))
```

The resolved rate limit key is available to downstream handlers via
`httpmw.KeyFromContext(r.Context())`.

Compatible with any router that accepts `func(http.Handler) http.Handler`:

```go
r.Use(mw.Middleware) // chi, gorilla/mux, etc.
```

## Framework Middleware

First-class adapters for Gin, Echo and Fiber live in **separate nested modules**
under `middleware/`, so the core library keeps a zero-dependency `go.mod`. Each
adapter exposes the same option set as the `http` middleware, so behaviour and
headers (`X-RateLimit-*`, `Retry-After`) are identical across frameworks.

```go
import (
    "github.com/atop0914/golimiter"
    ginmw   "github.com/atop0914/golimiter/middleware/gin"
    echomw  "github.com/atop0914/golimiter/middleware/echo"
    fibermw "github.com/atop0914/golimiter/middleware/fiber"
)
```

### Gin

```go
limiter, _ := golimiter.New(golimiter.WithAlgorithm(golimiter.NewTokenBucket(100, 200)))

r := gin.New()
r.Use(ginmw.New(limiter, ginmw.WithIPKey())) // returns gin.HandlerFunc
r.GET("/api", handler)
```

### Echo

```go
e := echo.New()
e.Use(echomw.New(limiter, echomw.WithIPKey())) // returns echo.MiddlewareFunc
e.GET("/api", handler)
```

### Fiber

```go
app := fiber.New()
app.Use(fibermw.New(limiter, fibermw.WithIPKey())) // returns fiber.Handler
app.Get("/api", handler)
```

### Options

Each adapter accepts the same options, prefixed with the package name:
`WithIPKey(trustForwarded ...bool)`, `WithHeaderKey(header)`, `WithKeyExtractor(fn)`,
`WithStatusCode(code)`, `WithDenyHandler(fn)`, `WithLimitHeaders(bool)`,
`WithRetryAfter(bool)`, `WithFailOpen(bool)`.

The resolved rate limit key is exposed downstream via `ginmw.KeyFromContext(c)`,
`echomw.KeyFromContext(c)` and `fibermw.KeyFromContext(c)`.

## gRPC Interceptor

Server-side interceptors for both unary and streaming RPCs live in the
`middleware/grpc` nested module (same zero-dependency-core pattern as the
framework adapters). Rejected RPCs return `codes.ResourceExhausted` with a
standard `RetryInfo` status detail, `x-ratelimit-*` response metadata and a
`grpc-retry-pushback-ms` trailer, so gRPC-aware clients back off automatically.

```go
import (
    "google.golang.org/grpc"

    "github.com/atop0914/golimiter"
    grpcmw "github.com/atop0914/golimiter/middleware/grpc"
)

limiter, _ := golimiter.New(golimiter.WithAlgorithm(golimiter.NewTokenBucket(100, 200)))

mw := grpcmw.New(limiter, grpcmw.WithHeaderKey("x-api-key"))
s := grpc.NewServer(
    grpc.ChainUnaryInterceptor(mw.Unary()),
    grpc.ChainStreamInterceptor(mw.Stream()),
)
```

By default the full method name (`/pkg.Service/Method`) is the rate limit key;
per-client limiting is one line away with `WithHeaderKey`. Available options:

| Option | Description |
|--------|-------------|
| `WithKeyExtractor(fn)` | Custom extractor `func(ctx, fullMethod) string` |
| `WithHeaderKey(header)` | Use a metadata value (e.g. `x-api-key`) as the key |
| `WithCode(code)` | Status code for rejections (default `ResourceExhausted`) |
| `WithDenyHandler(fn)` | Custom rejection handler (receives the `Result`) |
| `WithLimitHeaders(bool)` | Toggle `x-ratelimit-*` response metadata (default on) |
| `WithRetryAfter(bool)` | Toggle `retry-after` metadata + pushback trailer (default on) |
| `WithFailOpen(bool)` | Pass through when the limiter errors / key is missing (default off) |

The `RetryInfo` status detail carries the exact retry delay, and the
`grpc-retry-pushback-ms` trailer gives grpc-go clients the native pushback
signal. Streaming RPCs are checked once when the stream is opened.

## Algorithms

### Token Bucket
Allows bursts up to the bucket capacity, refills at a constant rate.
```go
golimiter.NewTokenBucket(rate float64, burst int)
// rate: tokens per second, burst: max bucket capacity
```

### Sliding Window Log
Tracks exact request timestamps. Most accurate but higher memory usage.
```go
golimiter.NewSlidingWindowLog(limit int64, window time.Duration)
// limit: max requests within the window, window: sliding window duration
```

### Sliding Window Counter
Hybrid approach using weighted counters. Good balance of accuracy and efficiency.
```go
golimiter.NewSlidingWindowCounter(limit int64, window time.Duration)
// limit: max requests within the window, window: sliding window duration
```

### Leaky Bucket
Processes requests at a constant rate. Smooths traffic.
```go
golimiter.NewLeakyBucket(rate float64, capacity int)
// rate: leak rate (requests/sec), capacity: max bucket size
```

### GCRA (Generic Cell Rate Algorithm)
Exact TAT-based scheduling with O(1) memory per key. The engine behind
Redis rate limiters; ideal for high-throughput scenarios.
```go
golimiter.NewGCRA(rate float64, burst int)
// rate: sustained requests per second, burst: max burst size
```

## Dynamic Configuration

GoLimiter supports changing limits **at runtime** without rebuilding the
limiter — useful for rate-limit tuning, feature flags, and tiered plans.

### Hot reload (`SetRate` / `SetBurst`)

Every built-in algorithm implements `Configurable`, so you can update
the global rate and burst on the fly. The change is atomic; existing
per-key state self-corrects (token buckets refill at the new rate,
capacities are clamped), so no state reset or limiter rebuild is needed.

```go
l, _ := golimiter.New(
    golimiter.WithAlgorithm(golimiter.NewTokenBucket(10, 20)),
    golimiter.WithStore(golimiter.NewMemoryStore()),
)

// Raise the global limit during a traffic surge.
l.SetRate(100)   // 100 tokens/sec
l.SetBurst(200)  // burst up to 200

// Invalid values are rejected and leave the current config untouched.
err := l.SetRate(0) // golimiter.ErrInvalidConfig
```

`SetRate`/`SetBurst` cost ~25 ns and can be called concurrently with
`Allow` (race-free, verified with `-race`).

### Per-key rules (`RuleRegistry`)

Give individual keys their own quotas — e.g. VIP users a higher burst,
free tier a lower rate — via a rule registry consulted on every request.

```go
rules := golimiter.NewRuleRegistry()
rules.Set(golimiter.Rule{
    Pattern: "vip:*", // glob: exact key, "vip:*", "user:?", "*"
    Rate:    500,     // sustained requests/sec for matching keys
    Burst:   1000,    // burst capacity for matching keys
    TTL:     24 * time.Hour, // optional; 0 = never expires
})

l, _ := golimiter.New(
    golimiter.WithAlgorithm(golimiter.NewTokenBucket(10, 20)),
    golimiter.WithStore(golimiter.NewMemoryStore()),
    golimiter.WithRuleRegistry(rules), // or l.SetRules(rules) later
)

l.Allow(ctx, "user:1")   // default: 10/sec
l.Allow(ctx, "vip:42")   // rule:   500/sec, burst 1000
```

Matching order: an exact rule for the key wins, otherwise the **longest**
matching glob pattern. Rules expire lazily on lookup and are purged by the
limiter's cleanup loop, so a promotional rule disappears automatically:

```go
rules.Set(golimiter.Rule{Pattern: "promo:*", Rate: 100, Burst: 100,
    TTL: 30 * time.Minute})
```

Registry operations (`Set`/`Remove`/`Lookup`/`Cleanup`) are safe for
concurrent use and can be called while requests are being limited.
Window-based algorithms (Sliding Window Log/Counter) use the rule's
`Burst` as the per-window request limit.

## Storage Backends

### In-Memory (default)
```go
golimiter.New(
    golimiter.WithStore(golimiter.NewMemoryStore()),
)
```

### Redis (optional)

The Redis backend lives in the `store/redis` nested module, so the core keeps
its zero-dependency `go.mod`. It implements the full `golimiter.Store`
interface and works with standalone, cluster and ring clients
(`redis.UniversalClient`).

```go
import (
    "github.com/redis/go-redis/v9"
    "github.com/atop0914/golimiter"
    redisstore "github.com/atop0914/golimiter/store/redis"
)

rdb := redis.NewClient(&redis.Options{Addr: "localhost:6379"})

store := redisstore.New(rdb, redisstore.WithPrefix("app:ratelimit:"))

limiter, _ := golimiter.New(
    golimiter.WithAlgorithm(golimiter.NewSlidingWindowLog(time.Minute, 100)),
    golimiter.WithStore(store),
)
defer limiter.Close() // also closes rdb
```

#### Options

| Option | Description |
|--------|-------------|
| `WithPrefix(prefix)` | Key namespace, default `"golimiter:"` (empty string disables) |
| `WithEncoding(enc)` | State serialization: `"json"` (default, human-readable) or `"gob"` (compact binary) |

#### Design notes

- **Atomic counters** — `Increment` is a single Lua script that creates the
  key with the initial value + TTL, or `INCR`s it and refreshes the TTL, in
  one atomic step. A plain `INCR` + separate `EXPIRE` would race between the
  two commands.
- **TTL refresh** — active keys never expire mid-window: every `Increment`
  refreshes the TTL. Sub-millisecond TTLs are rounded up to 1ms.
- **State round-trip** — `State` (Count/Tokens/LastRefill/WindowStart/Metadata)
  is serialized as JSON or gob. Counters written by `Increment` are kept as
  native Redis integers and transparently read back as `State{Count: n}`.
- **`ErrKeyNotFound`** — `Get` returns `golimiter.ErrKeyNotFound` for missing
  or expired keys, identical to the in-memory store.

## Observability

GoLimiter ships two optional nested modules for production monitoring.
Both integrate through the middleware result-observer hooks, so **blocked
requests are observed too** — not just the ones that pass.

### Prometheus metrics (`github.com/atop0914/golimiter/metrics`)

Three metric families: `requests_total`, `blocked_total` (labelled by
`key`/`algorithm`) and `request_duration_seconds` (histogram).

```go
import (
    "net/http"
    "github.com/atop0914/golimiter/metrics"
)

m := metrics.New(metrics.WithNamespace("myapp"))
http.Handle("/metrics", m.Handler())
// Wrap the limiter to record every check:
limiter = metrics.Wrap(limiter, m, metrics.WithAlgorithm("token_bucket"))
// Or wire via middleware: m.HTTPMiddlewareOption("token_bucket") /
// m.GRPCObserver("token_bucket").
```

### OpenTelemetry tracing (`github.com/atop0914/golimiter/otel`)

A `golimiter.allow` span is emitted per check with attributes
`key`/`algorithm`/`allowed`/`limit`/`remaining`/`retry_after`/
`check_latency_ms`. Being rate-limited is **not** an error — only store or
algorithm failures mark the span failed, so dashboards don't light up red
under normal throttling.

```go
import "github.com/atop0914/golimiter/otel"

// New creates the tracer; Wrap decorates a limiter so every Allow emits a span.
t := otel.New(otel.WithTracerProvider(tp))
limiter = t.Wrap(limiter, otel.WithAlgorithm("token_bucket"))
// t.HTTPMiddlewareOption("token_bucket") /
// t.GRPCObserver("token_bucket") plug into the middleware.
```

## Performance

All benchmarks run on identical conditions: 100k req/s allowance, single
key, 3 runs averaged (see `compare_bench_test.go`).

### BenchmarkAll (allowed path, single key)

| Algorithm | ns/op | B/op | allocs/op |
|-----------|-------|------|-----------|
| TokenBucket | 214 | 64 | 1 |
| SlidingWindowLog | 240 | 66 | 1 |
| SlidingWindowCounter | 276 | 64 | 1 |
| LeakyBucket | 260 | 64 | 1 |
| GCRA | 248 | 64 | 1 |

### Parallel (1000 keys, 2 goroutines)

| Algorithm | ns/op | B/op | allocs/op |
|-----------|-------|------|-----------|
| TokenBucket | 414 | 79 | 2 |
| SlidingWindowLog | 755 | 141 | 2 |
| SlidingWindowCounter | 439 | 79 | 2 |
| LeakyBucket | 433 | 79 | 2 |
| GCRA | 454 | 79 | 2 |

### Legacy single-algorithm benchmarks

```
BenchmarkTokenBucket_Allow-2          5269581    286 ns/op    64 B/op    1 allocs/op
BenchmarkTokenBucket_AllowParallel-2  2510548    535 ns/op    77 B/op    2 allocs/op
BenchmarkMemoryStore_Increment-2      4146129    309 ns/op    13 B/op    1 allocs/op
```

## Changelog

### v0.6.0 (unreleased)
- **Examples**: add `examples/dynamic-config` (per-key rules + hot reload +
  TTL expiry) and `examples/hot-reload` (runtime quota changes)
- **Docs**: fix constructor signatures in README
  (`NewSlidingWindowLog`/`NewSlidingWindowCounter` argument order,
  `NewLeakyBucket` parameter name); correct `otel.New` usage
- **Docs**: add full dynamic-configuration example and examples index

### v0.5.0
- **Dynamic configuration**: `SetRate`/`SetBurst` hot reload on every
  algorithm (`Configurable`), atomic, race-free with `Allow`
- **Per-key rules**: `RuleRegistry` with glob patterns (`vip:*`, `user:?`),
  longest-pattern-wins matching, TTL expiry and lazy cleanup
- Integration with callbacks, HTTP/gRPC middleware

### v0.4.0
- **Observability**: `metrics` submodule (Prometheus: requests, blocked,
  duration histogram) and `otel` submodule (per-check tracing spans)
- Result-observer hooks in HTTP and gRPC middleware so blocked requests
  are observed too

### v0.3.0
- **Redis store** (`store/redis`, nested module): atomic Lua increment,
  TTL refresh, JSON/gob encoding, `redis.UniversalClient` support

### v0.2.0
- **Middleware**: `net/http` middleware with `X-RateLimit-*` headers and
  `Retry-After`; adapters for Gin, Echo, Fiber (nested modules)
- **gRPC interceptors**: unary + streaming, `ResourceExhausted` with
  `RetryInfo` status detail and pushback trailer

### v0.1.0
- Core interfaces: `Algorithm`, `Store`, `KeyExtractor`, `Limiter`
- Algorithms: Token Bucket, Sliding Window Log, Sliding Window Counter,
  Leaky Bucket, GCRA
- In-memory store with TTL + cleanup; per-key rate limiting; callbacks
- Cross-algorithm comparison benchmarks (~250 ns/op allowed path)

## License

MIT
