package golimiter

import (
	"sync"
	"time"
)

// Rule is a per-key rate limit override. It lets you grant different
// quotas to different keys without rebuilding the limiter — for example
// VIP users get a higher burst, free tier gets a lower rate.
//
// Pattern supports glob matching:
//   - "user:42"        exact match for a single key
//   - "vip:*"          prefix match
//   - "user:?"         single-character wildcard
//   - "*"              matches everything (fallback rule)
//
// Lookup prefers exact matches, then the longest matching glob pattern.
type Rule struct {
	// Pattern is the exact key or glob pattern the rule applies to.
	Pattern string

	// Rate is the sustained requests per second for matching keys.
	Rate float64

	// Burst is the maximum burst capacity for matching keys.
	// For window-based algorithms (SlidingWindowLog/Counter) this is
	// the maximum requests allowed within the window.
	Burst int

	// TTL is how long the rule lives before it expires and is removed.
	// Zero means the rule never expires.
	TTL time.Duration
}

// ruleEntry is a Rule plus its expiry deadline.
type ruleEntry struct {
	rule      Rule
	expiresAt time.Time // zero time means never expires
}

// RuleRegistry stores per-key rate limit override rules.
//
// It is safe for concurrent use: Set/Remove/Lookup can be called from
// multiple goroutines while requests are being limited. Rules expire
// lazily on Lookup (an expired rule is dropped the next time it is
// consulted) and eagerly via Cleanup.
type RuleRegistry struct {
	mu    sync.RWMutex
	rules map[string]*ruleEntry
	now   func() time.Time
}

// NewRuleRegistry creates an empty rule registry.
func NewRuleRegistry() *RuleRegistry {
	return &RuleRegistry{
		rules: make(map[string]*ruleEntry),
		now:   time.Now,
	}
}

// Set adds or replaces a rule. It returns ErrInvalidConfig if the rule
// is not valid (empty pattern, non-positive rate or burst, negative TTL).
func (r *RuleRegistry) Set(rule Rule) error {
	if rule.Pattern == "" {
		return ErrInvalidConfig
	}
	if rule.Rate <= 0 {
		return ErrInvalidConfig
	}
	if rule.Burst < 1 {
		return ErrInvalidConfig
	}
	if rule.TTL < 0 {
		return ErrInvalidConfig
	}

	var expiresAt time.Time
	if rule.TTL > 0 {
		expiresAt = r.now().Add(rule.TTL)
	}

	r.mu.Lock()
	r.rules[rule.Pattern] = &ruleEntry{rule: rule, expiresAt: expiresAt}
	r.mu.Unlock()
	return nil
}

// SetMany adds several rules in one call. Rules are applied in order;
// if any rule is invalid the previously valid ones are kept and the
// invalid rule is skipped.
func (r *RuleRegistry) SetMany(rules ...Rule) error {
	var firstErr error
	for _, rule := range rules {
		if err := r.Set(rule); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Remove deletes a rule by its pattern. It returns true if a rule was
// actually removed.
func (r *RuleRegistry) Remove(pattern string) bool {
	r.mu.Lock()
	_, ok := r.rules[pattern]
	delete(r.rules, pattern)
	r.mu.Unlock()
	return ok
}

// Lookup finds the rule that applies to key.
//
// Match order:
//  1. an exact rule for the key itself;
//  2. otherwise the longest matching glob pattern.
//
// Expired rules are dropped lazily — if the matched entry has expired
// it is removed and treated as a miss.
func (r *RuleRegistry) Lookup(key string) (*Rule, bool) {
	if key == "" {
		return nil, false
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	if entry, ok := r.rules[key]; ok {
		if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
			delete(r.rules, key)
			return nil, false
		}
		rule := entry.rule
		return &rule, true
	}

	// Glob match: pick the longest matching pattern.
	var best *ruleEntry
	var bestLen int
	for pattern, entry := range r.rules {
		if len(pattern) <= bestLen {
			continue
		}
		if !matchPattern(pattern, key) {
			continue
		}
		if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
			// Drop the expired entry, it can no longer match.
			delete(r.rules, pattern)
			continue
		}
		best = entry
		bestLen = len(pattern)
	}

	if best == nil {
		return nil, false
	}
	rule := best.rule
	return &rule, true
}

// Cleanup removes all expired rules and returns how many were removed.
// Call it periodically (or from the Limiter cleanup loop) to keep the
// registry from growing with expired entries.
func (r *RuleRegistry) Cleanup() int {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := r.now()
	removed := 0
	for pattern, entry := range r.rules {
		if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
			delete(r.rules, pattern)
			removed++
		}
	}
	return removed
}

// Len returns the number of rules currently in the registry
// (including not-yet-expired entries).
func (r *RuleRegistry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.rules)
}

// matchPattern reports whether key matches the glob pattern.
// Supported wildcards:
//   - '*' matches any sequence of characters (including none)
//   - '?' matches exactly one character
//
// The pattern must match the entire key.
func matchPattern(pattern, key string) bool {
	// Classic two-pointer backtracking glob match.
	pi, ki := 0, 0
	star := -1
	starKi := 0

	for ki < len(key) {
		if pi < len(pattern) && (pattern[pi] == '?' || pattern[pi] == key[ki]) {
			pi++
			ki++
		} else if pi < len(pattern) && pattern[pi] == '*' {
			star = pi
			starKi = ki
			pi++
		} else if star >= 0 {
			pi = star + 1
			starKi++
			ki = starKi
		} else {
			return false
		}
	}

	// Consume trailing '*'s.
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}
