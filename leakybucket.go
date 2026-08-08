package golimiter

import (
	"context"
	"math"
	"sync"
	"time"
)

// LeakyBucket implements the Leaky Bucket algorithm.
// It processes requests at a constant rate and provides a buffer for bursts.
// Incoming requests fill the bucket; if the bucket is full, requests are denied.
// The bucket leaks (empties) at a constant rate, making room for more requests.
//
// This algorithm is ideal for smoothing out traffic spikes and ensuring
// a steady processing rate, especially in queue-based systems.
//
// Parameters:
//   - rate: requests processed per second (leak rate)
//   - capacity: maximum number of buffered requests (bucket size)
//
// Example: rate=10, capacity=20 means 10 req/sec sustained, up to 20 buffered.
type LeakyBucket struct {
	mu       sync.Mutex
	rate     float64 // requests per second (leak rate)
	capacity float64 // bucket capacity
	buckets  map[string]*leakyBucketState
	rules    *RuleRegistry // optional per-key overrides
}

// leakyBucketState holds the per-key state for leaky bucket.
type leakyBucketState struct {
	water    float64 // current water level
	lastLeak time.Time
}

// NewLeakyBucket creates a new Leaky Bucket algorithm.
//   - rate: requests processed per second (leak rate)
//   - capacity: maximum number of requests that can be buffered
func NewLeakyBucket(rate float64, capacity int) *LeakyBucket {
	return &LeakyBucket{
		rate:     rate,
		capacity: float64(capacity),
		buckets:  make(map[string]*leakyBucketState),
	}
}

// Allow checks if a request is allowed (has room in the bucket).
func (lb *LeakyBucket) Allow(_ context.Context, key string, _ Store) (*Result, error) {
	lb.mu.Lock()
	defer lb.mu.Unlock()

	// Resolve effective limits: per-key rule overrides the defaults.
	rate, capacity := lb.rate, lb.capacity
	if lb.rules != nil {
		if r, ok := lb.rules.Lookup(key); ok {
			rate, capacity = r.Rate, float64(r.Burst)
		}
	}

	now := time.Now()
	state, ok := lb.buckets[key]

	if !ok {
		// First request: bucket starts empty, add one unit of water.
		state = &leakyBucketState{
			water:    1.0,
			lastLeak: now,
		}
		lb.buckets[key] = state

		remaining := int64(capacity) - 1
		if remaining < 0 {
			remaining = 0
		}

		// Reset is when the bucket is expected to fully drain.
		resetIn := time.Duration(state.water/rate*1000) * time.Millisecond
		if resetIn < time.Second/time.Millisecond {
			resetIn = time.Duration(1.0/rate*1000) * time.Millisecond
		}

		return &Result{
			Allowed:   true,
			Limit:     int64(capacity),
			Remaining: remaining,
			Reset:     now.Add(resetIn),
		}, nil
	}

	// Leak: only leak if meaningful time has passed (>= 1 microsecond).
	// This guards against float precision issues where near-zero time diffs
	// cause water to round just below capacity and incorrectly allow bursts.
	elapsed := now.Sub(state.lastLeak)
	if elapsed >= time.Microsecond {
		leaked := elapsed.Seconds() * rate
		state.water = math.Max(0, state.water-leaked)
		state.lastLeak = now
	}

	if state.water < capacity {
		// Allow: add one unit of water.
		state.water += 1.0
		remaining := int64(math.Floor(capacity - state.water))
		if remaining < 0 {
			remaining = 0
		}

		return &Result{
			Allowed:   true,
			Limit:     int64(capacity),
			Remaining: remaining,
			Reset:     now.Add(time.Duration(state.water/rate*1000) * time.Millisecond),
		}, nil
	}

	// Deny: calculate retry-after (time until at least one slot is free).
	deficit := state.water - capacity + 1.0 // amount to leak to make room for one more
	if deficit < 0 {
		deficit = 0
	}
	retryAfter := time.Duration(deficit/rate*1000) * time.Millisecond
	if retryAfter < time.Millisecond {
		retryAfter = time.Millisecond
	}

	return &Result{
		Allowed:    false,
		Limit:      int64(capacity),
		Remaining:  0,
		Reset:      now.Add(retryAfter),
		RetryAfter: retryAfter,
	}, nil
}

// Reset clears the state for a key, allowing requests to flow again.
func (lb *LeakyBucket) Reset(_ context.Context, key string, _ Store) error {
	lb.mu.Lock()
	defer lb.mu.Unlock()
	delete(lb.buckets, key)
	return nil
}

// Rate returns the configured leak rate (requests per second).
func (lb *LeakyBucket) Rate() float64 {
	return lb.rate
}

// Capacity returns the configured bucket capacity.
func (lb *LeakyBucket) Capacity() int {
	return int(lb.capacity)
}

// SetRate updates the leak rate at runtime (hot reload).
func (lb *LeakyBucket) SetRate(rate float64) error {
	if rate <= 0 {
		return ErrInvalidConfig
	}
	lb.mu.Lock()
	lb.rate = rate
	lb.mu.Unlock()
	return nil
}

// SetBurst updates the bucket capacity at runtime (hot reload).
func (lb *LeakyBucket) SetBurst(burst int) error {
	if burst < 1 {
		return ErrInvalidConfig
	}
	lb.mu.Lock()
	lb.capacity = float64(burst)
	lb.mu.Unlock()
	return nil
}

// SetRules installs (or clears with nil) the per-key rule registry.
func (lb *LeakyBucket) SetRules(rules *RuleRegistry) {
	lb.mu.Lock()
	lb.rules = rules
	lb.mu.Unlock()
}
