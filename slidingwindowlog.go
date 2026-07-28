package golimiter

import (
	"context"
	"sync"
	"time"
)

// SlidingWindowLog implements the Sliding Window Log algorithm.
// It maintains a log of request timestamps for each key and ensures
// that no more than maxReqs requests occur within a sliding window
// of windowSize duration.
//
// This algorithm provides precise rate limiting — it tracks every
// request timestamp and slides continuously. It uses more memory
// than Sliding Window Counter but offers exact accounting.
//
// How it works:
//  1. Each request timestamp is recorded in a per-key log
//  2. On each request, entries older than the window are pruned
//  3. If the remaining log count is < maxReqs, the request is allowed
//  4. Otherwise, the request is denied with retry-after = oldest + window - now
//
// Parameters:
//   - maxReqs: maximum number of requests allowed within the window
//   - windowSize: the sliding window duration (e.g., 1 second)
//
// Example: maxReqs=10, windowSize=1s means 10 requests/sec with continuous sliding.
type SlidingWindowLog struct {
	mu         sync.Mutex
	maxReqs    int64
	windowSize time.Duration
	logs       map[string][]time.Time
}

// NewSlidingWindowLog creates a new Sliding Window Log algorithm.
//   - maxReqs: maximum number of requests allowed within the window
//   - windowSize: the sliding window duration (e.g., 1*time.Second)
func NewSlidingWindowLog(maxReqs int64, windowSize time.Duration) *SlidingWindowLog {
	return &SlidingWindowLog{
		maxReqs:    maxReqs,
		windowSize: windowSize,
		logs:       make(map[string][]time.Time),
	}
}

// Allow checks if a request is allowed under the sliding window log.
// It prunes expired entries and checks if the current count is within limits.
func (sw *SlidingWindowLog) Allow(_ context.Context, key string, _ Store) (*Result, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()

	now := time.Now()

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

	windowStart := now.Add(-sw.windowSize)

	// Get or initialize the log for this key.
	log, ok := sw.logs[key]

	// Prune entries outside the window.
	if ok {
		firstValid := 0
		for firstValid < len(log) && log[firstValid].Before(windowStart) {
			firstValid++
		}
		if firstValid > 0 {
			log = log[firstValid:]
		}
	}

	if !ok || len(log) == 0 {
		// Fresh window: allow with one entry.
		log = make([]time.Time, 0, 64)
		log = append(log, now)
		sw.logs[key] = log

		return &Result{
			Allowed:   true,
			Limit:     sw.maxReqs,
			Remaining: sw.maxReqs - 1,
			Reset:     now.Add(sw.windowSize),
		}, nil
	}

	if int64(len(log)) < sw.maxReqs {
		// Allow: add current timestamp.
		log = append(log, now)
		sw.logs[key] = log

		return &Result{
			Allowed:   true,
			Limit:     sw.maxReqs,
			Remaining: sw.maxReqs - int64(len(log)),
			Reset:     log[0].Add(sw.windowSize),
		}, nil
	}

	// Deny: calculate retry-after from the oldest entry in the window.
	oldestAllowed := log[0].Add(sw.windowSize)
	retryAfter := oldestAllowed.Sub(now)
	if retryAfter < time.Millisecond {
		retryAfter = time.Millisecond
	}

	return &Result{
		Allowed:    false,
		Limit:      sw.maxReqs,
		Remaining:  0,
		Reset:      oldestAllowed,
		RetryAfter: retryAfter,
	}, nil
}

// Reset clears the log for a key, allowing requests to flow again.
func (sw *SlidingWindowLog) Reset(_ context.Context, key string, _ Store) error {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	delete(sw.logs, key)
	return nil
}

// MaxRequests returns the configured maximum requests per window.
func (sw *SlidingWindowLog) MaxRequests() int64 {
	return sw.maxReqs
}

// WindowSize returns the configured sliding window duration.
func (sw *SlidingWindowLog) WindowSize() time.Duration {
	return sw.windowSize
}
