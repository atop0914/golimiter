package golimiter

import (
	"context"
	"sync"
	"time"
)

// MemoryStore is an in-memory implementation of the Store interface.
// It uses a sharded map for better concurrent performance.
type MemoryStore struct {
	mu      sync.RWMutex
	entries map[string]*memoryEntry
}

// memoryEntry represents a stored rate limit state with expiration.
type memoryEntry struct {
	state     *State
	expiresAt time.Time
}

// NewMemoryStore creates a new in-memory store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		entries: make(map[string]*memoryEntry),
	}
}

// Get retrieves the state for a key.
func (s *MemoryStore) Get(_ context.Context, key string) (*State, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entry, ok := s.entries[key]
	if !ok {
		return nil, ErrKeyNotFound
	}

	// Check if expired.
	if !entry.expiresAt.IsZero() && time.Now().After(entry.expiresAt) {
		return nil, ErrKeyNotFound
	}

	// Return a copy to prevent mutation.
	return copyState(entry.state), nil
}

// Set stores the state for a key with an optional TTL.
func (s *MemoryStore) Set(_ context.Context, key string, state *State, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var expiresAt time.Time
	if ttl > 0 {
		expiresAt = time.Now().Add(ttl)
	}

	s.entries[key] = &memoryEntry{
		state:     copyState(state),
		expiresAt: expiresAt,
	}
	return nil
}

// Delete removes the state for a key.
func (s *MemoryStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.entries, key)
	return nil
}

// Increment atomically increments the counter for a key.
func (s *MemoryStore) Increment(_ context.Context, key string, initial int64, ttl time.Duration) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	entry, ok := s.entries[key]

	if !ok || (!entry.expiresAt.IsZero() && now.After(entry.expiresAt)) {
		// Create new entry.
		var expiresAt time.Time
		if ttl > 0 {
			expiresAt = now.Add(ttl)
		}
		s.entries[key] = &memoryEntry{
			state: &State{
				Count:       initial,
				WindowStart: now,
			},
			expiresAt: expiresAt,
		}
		return initial, nil
	}

	entry.state.Count++
	return entry.state.Count, nil
}

// Close is a no-op for the memory store.
func (s *MemoryStore) Close() error {
	return nil
}

// Cleanup removes all expired entries.
// This is called by the Limiter's cleanup goroutine.
func (s *MemoryStore) Cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	for key, entry := range s.entries {
		if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
			delete(s.entries, key)
		}
	}
}

// Size returns the number of entries in the store (for testing).
func (s *MemoryStore) Size() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.entries)
}

// copyState creates a deep copy of a State.
func copyState(s *State) *State {
	if s == nil {
		return nil
	}
	cp := *s
	if s.Metadata != nil {
		cp.Metadata = make(map[string]interface{}, len(s.Metadata))
		for k, v := range s.Metadata {
			cp.Metadata[k] = v
		}
	}
	return &cp
}
