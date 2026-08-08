package golimiter

import (
	"sync"
	"testing"
	"time"
)

func TestMatchPattern(t *testing.T) {
	tests := []struct {
		pattern string
		key     string
		want    bool
	}{
		{"vip:*", "vip:1", true},
		{"vip:*", "vip:", true},
		{"vip:*", "vip", false},
		{"vip:*", "user:1", false},
		{"user:?", "user:1", true},
		{"user:?", "user:12", false},
		{"user:?", "user:", false},
		{"*", "anything", true},
		{"*", "", true},
		{"user:*:admin", "user:42:admin", true},
		{"user:*:admin", "user:42:user", false},
		{"a*b*c", "aXbYc", true},
		{"a*b*c", "abc", true},
		{"a*b*c", "aXbY", false},
		{"exact", "exact", true},
		{"exact", "exact1", false},
		{"", "x", false},
		{"*x*", "axa", true},
		{"**", "ab", true},
	}

	for _, tt := range tests {
		if got := matchPattern(tt.pattern, tt.key); got != tt.want {
			t.Errorf("matchPattern(%q, %q) = %v, want %v", tt.pattern, tt.key, got, tt.want)
		}
	}
}

func TestRuleRegistry_SetAndLookupExact(t *testing.T) {
	reg := NewRuleRegistry()
	if err := reg.Set(Rule{Pattern: "user:42", Rate: 10, Burst: 20}); err != nil {
		t.Fatalf("Set: %v", err)
	}

	rule, ok := reg.Lookup("user:42")
	if !ok {
		t.Fatal("Lookup(user:42) miss, want hit")
	}
	if rule.Rate != 10 || rule.Burst != 20 {
		t.Fatalf("rule = %+v, want rate=10 burst=20", rule)
	}

	// Unrelated keys must miss.
	if _, ok := reg.Lookup("user:43"); ok {
		t.Fatal("Lookup(user:43) hit, want miss")
	}
	if _, ok := reg.Lookup(""); ok {
		t.Fatal("Lookup(empty) hit, want miss")
	}
}

func TestRuleRegistry_GlobPatterns(t *testing.T) {
	reg := NewRuleRegistry()
	reg.SetMany(
		Rule{Pattern: "vip:*", Rate: 100, Burst: 200},
		Rule{Pattern: "user:?:free", Rate: 1, Burst: 5},
	)

	rule, ok := reg.Lookup("vip:alice")
	if !ok || rule.Rate != 100 || rule.Burst != 200 {
		t.Fatalf("vip:alice -> %+v ok=%v, want rate=100 burst=200", rule, ok)
	}

	rule, ok = reg.Lookup("user:x:free")
	if !ok || rule.Rate != 1 || rule.Burst != 5 {
		t.Fatalf("user:x:free -> %+v ok=%v, want rate=1 burst=5", rule, ok)
	}

	if _, ok := reg.Lookup("user:xy:free"); ok {
		t.Fatal("user:xy:free should not match user:?:free")
	}
}

func TestRuleRegistry_LongestPatternWins(t *testing.T) {
	reg := NewRuleRegistry()
	reg.SetMany(
		Rule{Pattern: "api:*", Rate: 10, Burst: 10},
		Rule{Pattern: "api:vip:*", Rate: 500, Burst: 1000},
	)

	// Both patterns match; the longest must win.
	rule, ok := reg.Lookup("api:vip:1")
	if !ok || rule.Burst != 1000 {
		t.Fatalf("api:vip:1 -> burst=%d ok=%v, want 1000 (longest match)", rule.Burst, ok)
	}

	rule, ok = reg.Lookup("api:other")
	if !ok || rule.Burst != 10 {
		t.Fatalf("api:other -> burst=%d ok=%v, want 10", rule.Burst, ok)
	}
}

func TestRuleRegistry_TTLExpiryLazy(t *testing.T) {
	base := time.Now()
	reg := NewRuleRegistry()
	reg.now = func() time.Time { return base }

	if err := reg.Set(Rule{Pattern: "temp:*", Rate: 10, Burst: 10, TTL: 100 * time.Millisecond}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if err := reg.Set(Rule{Pattern: "perm:*", Rate: 10, Burst: 10}); err != nil {
		t.Fatalf("Set: %v", err)
	}

	if _, ok := reg.Lookup("temp:1"); !ok {
		t.Fatal("temp:1 should be alive before expiry")
	}
	if _, ok := reg.Lookup("perm:1"); !ok {
		t.Fatal("perm:1 should never expire")
	}

	// Advance the clock past TTL.
	reg.now = func() time.Time { return base.Add(200 * time.Millisecond) }

	if _, ok := reg.Lookup("temp:1"); ok {
		t.Fatal("temp:1 should have expired lazily")
	}
	if reg.Len() != 1 {
		t.Fatalf("Len() = %d, want 1 (expired entry dropped lazily)", reg.Len())
	}
	if _, ok := reg.Lookup("perm:1"); !ok {
		t.Fatal("perm:1 must still match")
	}
}

func TestRuleRegistry_Cleanup(t *testing.T) {
	base := time.Now()
	reg := NewRuleRegistry()
	reg.now = func() time.Time { return base }

	reg.Set(Rule{Pattern: "a:*", Rate: 1, Burst: 1, TTL: 10 * time.Millisecond})
	reg.Set(Rule{Pattern: "b:*", Rate: 1, Burst: 1, TTL: 10 * time.Millisecond})
	reg.Set(Rule{Pattern: "c:*", Rate: 1, Burst: 1})

	reg.now = func() time.Time { return base.Add(time.Second) }

	if n := reg.Cleanup(); n != 2 {
		t.Fatalf("Cleanup() = %d, want 2", n)
	}
	if reg.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", reg.Len())
	}
	// Second cleanup removes nothing.
	if n := reg.Cleanup(); n != 0 {
		t.Fatalf("second Cleanup() = %d, want 0", n)
	}
}

func TestRuleRegistry_Remove(t *testing.T) {
	reg := NewRuleRegistry()
	reg.Set(Rule{Pattern: "x:*", Rate: 1, Burst: 1})

	if !reg.Remove("x:*") {
		t.Fatal("Remove(x:*) = false, want true")
	}
	if reg.Remove("x:*") {
		t.Fatal("second Remove(x:*) = true, want false")
	}
	if reg.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", reg.Len())
	}
	if _, ok := reg.Lookup("x:1"); ok {
		t.Fatal("Lookup after Remove should miss")
	}
}

func TestRuleRegistry_InvalidRules(t *testing.T) {
	reg := NewRuleRegistry()
	cases := []Rule{
		{Pattern: "", Rate: 1, Burst: 1},           // empty pattern
		{Pattern: "a", Rate: 0, Burst: 1},          // zero rate
		{Pattern: "b", Rate: -1, Burst: 1},         // negative rate
		{Pattern: "c", Rate: 1, Burst: 0},          // zero burst
		{Pattern: "d", Rate: 1, Burst: -5},         // negative burst
		{Pattern: "e", Rate: 1, Burst: 1, TTL: -1}, // negative TTL
	}
	for _, tc := range cases {
		if err := reg.Set(tc); err != ErrInvalidConfig {
			t.Errorf("Set(%+v) = %v, want ErrInvalidConfig", tc, err)
		}
	}
	if reg.Len() != 0 {
		t.Fatalf("Len() = %d, want 0 (no invalid rules stored)", reg.Len())
	}
}

func TestRuleRegistry_Concurrent(t *testing.T) {
	reg := NewRuleRegistry()
	reg.Set(Rule{Pattern: "base:*", Rate: 5, Burst: 5})

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			pattern := "g" + string(rune('0'+g)) + ":*"
			for i := 0; i < 200; i++ {
				reg.Set(Rule{Pattern: pattern, Rate: float64(i%10 + 1), Burst: i%5 + 1, TTL: 50 * time.Millisecond})
				reg.Lookup("g0:key")
				reg.Lookup("base:key")
				reg.Len()
				if i%50 == 0 {
					reg.Cleanup()
				}
				if i%100 == 0 {
					reg.Remove(pattern)
				}
			}
		}(g)
	}
	wg.Wait()
}
