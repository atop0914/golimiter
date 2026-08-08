package golimiter

import (
	"context"
	"math"
	"sync"
	"time"
)

// GCRA implements the Generic Cell Rate Algorithm (GCRA), also known as
// the virtual scheduling algorithm (ITU-T I.371, RFC 5865). It is the
// algorithm used by Redis-based rate limiters and is a close cousin of
// the token bucket: requests are emitted at a sustained rate, with a
// bounded burst allowance.
//
// GCRA keeps a single per-key timestamp — the Theoretical Arrival Time
// (TAT) — so it uses O(1) memory per key and gives exact, deterministic
// rate control. The emission interval is 1/rate and the burst allowance
// is expressed as a time window:
//
//	emissionInterval = 1 / rate
//	limit            = burst * emissionInterval
//
// For each request:
//
//	TAT'    = max(TAT, now) + emissionInterval
//	allowAt = TAT' - limit
//	allow if allowAt <= now, otherwise deny (retry at allowAt)
//
// Parameters:
//   - rate: sustained requests per second
//   - burst: maximum number of requests allowed in a burst
//
// Example: rate=10, burst=5 means 10 req/sec sustained, bursts up to 5.
type GCRA struct {
	mu        sync.Mutex
	rate      float64       // sustained requests per second
	burst     int           // maximum burst size
	increment time.Duration // emission interval = 1/rate
	limit     time.Duration // burst window = burst * increment
	states    map[string]*gcraState
	rules     *RuleRegistry // optional per-key overrides
}

// deriveGcraParams computes the emission interval and burst window
// for the given rate and burst. Callers must hold g.mu.
func (g *GCRA) deriveGcraParams(rate float64, burst int) (time.Duration, time.Duration) {
	increment := time.Second
	if rate > 0 {
		increment = time.Duration(float64(time.Second) / rate)
	}
	// Guard against extreme rates where the interval rounds to zero.
	if increment < time.Nanosecond {
		increment = time.Nanosecond
	}
	return increment, time.Duration(float64(burst) * float64(increment))
}

// gcraState holds the per-key theoretical arrival time.
type gcraState struct {
	tat time.Time // theoretical arrival time of the next request
}

// NewGCRA creates a new GCRA rate limiter.
//   - rate: sustained requests per second (must be > 0; 0 or negative denies all)
//   - burst: maximum burst size (must be >= 1; 0 is treated as 1)
func NewGCRA(rate float64, burst int) *GCRA {
	if burst < 1 {
		burst = 1
	}
	g := &GCRA{
		rate:   rate,
		burst:  burst,
		states: make(map[string]*gcraState),
	}
	g.increment, g.limit = g.deriveGcraParams(rate, burst)
	return g
}

// Allow checks if a request is allowed under GCRA.
func (g *GCRA) Allow(_ context.Context, key string, _ Store) (*Result, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	// Resolve effective limits: per-key rule overrides the defaults.
	rate, burst := g.rate, g.burst
	if g.rules != nil {
		if r, ok := g.rules.Lookup(key); ok {
			rate, burst = r.Rate, r.Burst
		}
	}
	increment, limit := g.deriveGcraParams(rate, burst)

	now := time.Now()

	// Zero-value protection: rate <= 0 denies all requests.
	if rate <= 0 {
		return &Result{
			Allowed:    false,
			Limit:      0,
			Remaining:  0,
			Reset:      now.Add(time.Second),
			RetryAfter: time.Second,
		}, nil
	}

	state, ok := g.states[key]
	if !ok {
		state = &gcraState{tat: now}
		g.states[key] = state
	}

	// TAT' = max(TAT, now) + emissionInterval.
	tat := state.tat
	if tat.Before(now) {
		tat = now
	}
	newTat := tat.Add(increment)

	// allowAt = TAT' - burst window. If it is still in the future,
	// the burst allowance is exhausted and the request must wait.
	allowAt := newTat.Add(-limit)
	if allowAt.After(now) {
		retryAfter := allowAt.Sub(now)
		if retryAfter < time.Millisecond {
			retryAfter = time.Millisecond
		}
		return &Result{
			Allowed:    false,
			Limit:      int64(burst),
			Remaining:  0,
			Reset:      allowAt,
			RetryAfter: retryAfter,
		}, nil
	}

	// Allowed: advance the theoretical arrival time.
	state.tat = newTat

	// Remaining burst capacity = burst - used burst, where the used
	// burst is how many emission intervals newTat sits ahead of now.
	// Ceil so a partially-consumed interval still counts as used.
	used := int64(math.Ceil(float64(newTat.Sub(now)) / float64(increment)))
	if used < 0 {
		used = 0
	}
	remaining := int64(burst) - used
	if remaining < 0 {
		remaining = 0
	}

	return &Result{
		Allowed:   true,
		Limit:     int64(burst),
		Remaining: remaining,
		Reset:     now.Add(limit),
	}, nil
}

// Reset clears the state for a key, restoring the full burst allowance.
func (g *GCRA) Reset(_ context.Context, key string, _ Store) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.states, key)
	return nil
}

// Rate returns the configured sustained rate (requests per second).
func (g *GCRA) Rate() float64 {
	return g.rate
}

// Burst returns the configured maximum burst size.
func (g *GCRA) Burst() int {
	return g.burst
}

// SetRate updates the sustained rate at runtime (hot reload).
// The emission interval is recomputed; existing TAT timestamps keep
// their absolute meaning, so the new rate applies immediately.
func (g *GCRA) SetRate(rate float64) error {
	if rate <= 0 {
		return ErrInvalidConfig
	}
	g.mu.Lock()
	g.rate = rate
	g.increment, g.limit = g.deriveGcraParams(rate, g.burst)
	g.mu.Unlock()
	return nil
}

// SetBurst updates the maximum burst size at runtime (hot reload).
func (g *GCRA) SetBurst(burst int) error {
	if burst < 1 {
		return ErrInvalidConfig
	}
	g.mu.Lock()
	g.burst = burst
	g.increment, g.limit = g.deriveGcraParams(g.rate, burst)
	g.mu.Unlock()
	return nil
}

// SetRules installs (or clears with nil) the per-key rule registry.
func (g *GCRA) SetRules(rules *RuleRegistry) {
	g.mu.Lock()
	g.rules = rules
	g.mu.Unlock()
}
