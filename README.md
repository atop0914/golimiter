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
- **Rate Limit Headers**: X-RateLimit-Limit, X-RateLimit-Remaining, X-RateLimit-Reset, Retry-After
- **Observability**: Prometheus metrics, OpenTelemetry tracing
- **Zero Dependencies**: Core package has no external dependencies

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

## HTTP Middleware

```go
import (
    "net/http"
    "github.com/atop0914/golimiter"
    "github.com/atop0914/golimiter/middleware/http"
)

func main() {
    limiter, _ := golimiter.New(
        golimiter.WithAlgorithm(golimiter.NewTokenBucket(100, 200)),
    )
    defer limiter.Close()

    mux := http.NewServeMux()
    mux.HandleFunc("/api/", handler)

    // Wrap with rate limiter middleware
    http.ListenAndServe(":8080", ratelimit.HTTPMiddleware(limiter)(mux))
}
```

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
golimiter.NewSlidingWindowLog(window time.Duration, limit int64)
```

### Sliding Window Counter
Hybrid approach using weighted counters. Good balance of accuracy and efficiency.
```go
golimiter.NewSlidingWindowCounter(window time.Duration, limit int64)
```

### Leaky Bucket
Processes requests at a constant rate. Smooths traffic.
```go
golimiter.NewLeakyBucket(rate float64, burst int)
```

### GCRA (Generic Cell Rate Algorithm)
Exact TAT-based scheduling with O(1) memory per key. The engine behind
Redis rate limiters; ideal for high-throughput scenarios.
```go
golimiter.NewGCRA(rate float64, burst int)
// rate: sustained requests per second, burst: max burst size
```

## Storage Backends

### In-Memory (default)
```go
golimiter.New(
    golimiter.WithStore(golimiter.NewMemoryStore()),
)
```

### Redis (optional)
```go
import "github.com/atop0914/golimiter/store/redis"

golimiter.New(
    golimiter.WithStore(redis.NewStore(redisClient)),
)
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

## License

MIT
