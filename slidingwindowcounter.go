package golimiter

import (
	"context"
	"math"
	"sync"
	"time"
)

// SlidingWindowCounter implements the Sliding Window Counter algorithm.
// It approximates the sliding window by using two fixed-window counters:
// the previous complete window and the current window. It estimates the
// count within the true sliding window by interpolating between the two.
//
// This algorithm uses O(1) memory per key (vs. O(N) for Sliding Window Log)
// but sacrifices some precision for memory efficiency.
//
// How it works:
//  1. Time is divided into fixed windows of size windowSize
//  2. Two counters are maintained per key: previous window and current window
//  3. For each request, the estimated count is calculated as:
//     estimated = prevCounter * (1 - weight) + currCounter
//     where weight = (now - windowStart) / windowSize
//  4. If estimated < maxReqs, the request is allowed and currCounter is incremented
//
// Parameters:
//   - maxReqs: maximum number of requests allowed within the window
//   - windowSize: the sliding window duration (e.g., 1 second)
//
// Example: maxReqs=10, windowSize=1s means approximately 10 requests/sec.
type SlidingWindowCounter struct {
	mu         sync.Mutex
	maxReqs    int64
	windowSize time.Duration
	buckets    map[string]*windowCounter
}

// windowCounter holds the two fixed-window counters for a key.
type windowCounter struct {
	prevCount    int64 // counter for the previous complete window
	currCount    int64 // counter for the current window
	windowStart  int64 // start timestamp (UnixNano) of the current window
}

// NewSlidingWindowCounter creates a new Sliding Window Counter algorithm.
//   - maxReqs: maximum number of requests allowed within the window
//   - windowSize: the sliding window duration (e.g., 1*time.Second)
func NewSlidingWindowCounter(maxReqs int64, windowSize time.Duration) *SlidingWindowCounter {
	if windowSize <= 0 {
		windowSize = time.Second
	}
	return &SlidingWindowCounter{
		maxReqs:    maxReqs,
		windowSize: windowSize,
		buckets:    make(map[string]*windowCounter),
	}
}

// Allow checks if a request is allowed under the sliding window counter.
func (sw *SlidingWindowCounter) Allow(_ context.Context, key string, _ Store) (*Result, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()

	now := time.Now()
	windowSizeNano := sw.windowSize.Nanoseconds()
	windowStart := (now.UnixNano() / windowSizeNano) * windowSizeNano

	// If maxReqs is 0 or negative, deny all requests.
	if sw.maxReqs <= 0 {
		return &Result{
			Allowed:    false,
			Limit:      0,
			Remaining:  0,
			Reset:      now.Add(sw.windowSize),
			RetryAfter: sw.windowSize,
		}, nil
	}

	bc, ok := sw.buckets[key]
	if !ok {
		// First request: initialize counters.
		bc = &windowCounter{
			prevCount:   0,
			currCount:   1,
			windowStart: windowStart,
		}
		sw.buckets[key] = bc

		return &Result{
			Allowed:   true,
			Limit:     sw.maxReqs,
			Remaining: sw.maxReqs - 1,
			Reset:     time.Unix(0, windowStart).Add(sw.windowSize),
		}, nil
	}

	// Check if we've moved to a new window.
	if windowStart > bc.windowStart {
		// The current window becomes the previous window; start a new current window.
		bc.prevCount = bc.currCount
		bc.currCount = 0
		bc.windowStart = windowStart
	}

	// Calculate the estimated count in the sliding window.
	// weight = (now - windowStart) / windowSize (how far into the current window we are)
	elapsed := now.UnixNano() - windowStart
	weight := float64(elapsed) / float64(windowSizeNano)
	if weight > 1.0 {
		weight = 1.0
	}

	estimated := float64(bc.prevCount)*(1.0-weight) + float64(bc.currCount)

	if estimated < float64(sw.maxReqs) {
		// Allow: increment current counter.
		bc.currCount++

		return &Result{
			Allowed:   true,
			Limit:     sw.maxReqs,
			Remaining: int64(math.Floor(float64(sw.maxReqs) - estimated - 1.0)),
			Reset:     time.Unix(0, bc.windowStart).Add(sw.windowSize),
		}, nil
	}

	// Deny: calculate retry-after.
	resetTime := time.Unix(0, bc.windowStart).Add(sw.windowSize)
	retryAfter := resetTime.Sub(now)
	if retryAfter < time.Millisecond {
		retryAfter = time.Millisecond
	}

	return &Result{
		Allowed:    false,
		Limit:      sw.maxReqs,
		Remaining:  0,
		Reset:      resetTime,
		RetryAfter: retryAfter,
	}, nil
}

// Reset clears the counters for a key, allowing requests to flow again.
func (sw *SlidingWindowCounter) Reset(_ context.Context, key string, _ Store) error {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	delete(sw.buckets, key)
	return nil
}

// MaxRequests returns the configured maximum requests per window.
func (sw *SlidingWindowCounter) MaxRequests() int64 {
	return sw.maxReqs
}

// WindowSize returns the configured sliding window duration.
func (sw *SlidingWindowCounter) WindowSize() time.Duration {
	return sw.windowSize
}
