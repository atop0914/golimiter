// Package redisstore provides a Redis-backed implementation of golimiter.Store.
//
// It keeps the core golimiter package free of external dependencies: the Redis
// backend lives in its own nested module and is imported only by applications
// that actually need a distributed rate limit store.
//
// Features:
//   - Full golimiter.Store interface: Get/Set/Delete/Increment/Close
//   - Atomic create-or-increment via a Lua script (no TOCTOU between INCR and EXPIRE)
//   - State serialization in JSON (default) or gob
//   - Optional key prefix to namespace rate limit keys
//   - Works with redis.Client, redis.ClusterClient and redis.Ring (UniversalClient)
package redisstore

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/atop0914/golimiter"
	"github.com/redis/go-redis/v9"
)

// DefaultPrefix is prepended to every key unless overridden with WithPrefix.
const DefaultPrefix = "golimiter:"

// Supported State encodings.
const (
	// EncodingJSON serializes State with encoding/json (human readable,
	// cross-language compatible). This is the default.
	EncodingJSON = "json"
	// EncodingGob serializes State with encoding/gob (compact binary).
	EncodingGob = "gob"
)

// Options configures a RedisStore.
type Options struct {
	// Prefix is prepended to every key stored in Redis.
	// Defaults to DefaultPrefix ("golimiter:"). Empty disables the prefix.
	Prefix string
	// Encoding controls State serialization: EncodingJSON (default) or EncodingGob.
	Encoding string
}

// Option is a functional option for RedisStore.
type Option func(*Options)

// WithPrefix sets the key prefix. An empty string disables the prefix.
func WithPrefix(prefix string) Option {
	return func(o *Options) { o.Prefix = prefix }
}

// WithEncoding sets the State serialization encoding
// (EncodingJSON or EncodingGob).
func WithEncoding(enc string) Option {
	return func(o *Options) { o.Encoding = enc }
}

// RedisStore implements golimiter.Store on top of Redis.
//
// The zero value is not usable; construct one with New.
type RedisStore struct {
	client   redis.UniversalClient
	prefix   string
	encoding string
}

// New creates a RedisStore backed by the given client.
//
// The client may be a *redis.Client, *redis.ClusterClient or *redis.Ring —
// anything implementing redis.UniversalClient. The caller owns the client's
// lifecycle; Close on the store closes it too.
func New(client redis.UniversalClient, opts ...Option) *RedisStore {
	o := Options{Prefix: DefaultPrefix, Encoding: EncodingJSON}
	for _, opt := range opts {
		opt(&o)
	}
	if o.Encoding == "" {
		o.Encoding = EncodingJSON
	}
	return &RedisStore{
		client:   client,
		prefix:   o.Prefix,
		encoding: o.Encoding,
	}
}

// key returns the namespaced Redis key for a logical key.
func (s *RedisStore) key(k string) string {
	return s.prefix + k
}

// Get retrieves the state for a key.
// It returns golimiter.ErrKeyNotFound when the key does not exist.
func (s *RedisStore) Get(ctx context.Context, key string) (*golimiter.State, error) {
	raw, err := s.client.Get(ctx, s.key(key)).Bytes()
	if err == redis.Nil {
		return nil, golimiter.ErrKeyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("redisstore: get %q: %w", key, err)
	}
	state, err := s.decode(raw)
	if err != nil {
		return nil, fmt.Errorf("redisstore: decode %q: %w", key, err)
	}
	return state, nil
}

// Set stores the state for a key with an optional TTL.
// A non-positive TTL stores the key without expiration.
func (s *RedisStore) Set(ctx context.Context, key string, state *golimiter.State, ttl time.Duration) error {
	raw, err := s.encode(state)
	if err != nil {
		return fmt.Errorf("redisstore: encode %q: %w", key, err)
	}
	if ttl > 0 {
		return s.client.Set(ctx, s.key(key), raw, ttl).Err()
	}
	return s.client.Set(ctx, s.key(key), raw, 0).Err()
}

// Delete removes the state for a key.
// Deleting a missing key is not an error.
func (s *RedisStore) Delete(ctx context.Context, key string) error {
	return s.client.Del(ctx, s.key(key)).Err()
}

// incrementScript atomically creates-or-increments a counter key.
//
// KEYS[1] = full Redis key
// ARGV[1] = initial value (used when the key does not exist)
// ARGV[2] = TTL in milliseconds (0 = no expiry)
//
// A plain INCR followed by a separate EXPIRE would race: a request arriving
// between the two commands could observe a counter with no TTL (or a TTL from
// a previous window). Wrapping both in one Lua script makes the create-or-
// increment + expiry a single atomic step.
var incrementScript = redis.NewScript(`
local current = redis.call('GET', KEYS[1])
local ttl = tonumber(ARGV[2])
if not current then
    redis.call('SET', KEYS[1], ARGV[1])
    if ttl > 0 then
        redis.call('PEXPIRE', KEYS[1], ttl)
    end
    return tonumber(ARGV[1])
end
local value = redis.call('INCR', KEYS[1])
if ttl > 0 then
    redis.call('PEXPIRE', KEYS[1], ttl)
end
return value
`)

// Increment atomically increments the counter for a key.
//
// If the key does not exist it is created with the given initial value and TTL
// (mirroring MemoryStore.Increment semantics). The TTL is refreshed on every
// increment so active keys never expire mid-window. Returns the new value.
func (s *RedisStore) Increment(ctx context.Context, key string, initial int64, ttl time.Duration) (int64, error) {
	ms := int64(0)
	if ttl > 0 {
		ms = ttl.Milliseconds()
		if ms <= 0 {
			// Round sub-millisecond TTLs up to 1ms so the expiry is never
			// zero (which PEXPIRE would treat as "delete immediately").
			ms = 1
		}
	}
	n, err := incrementScript.Run(ctx, s.client, []string{s.key(key)}, initial, ms).Int64()
	if err != nil {
		return 0, fmt.Errorf("redisstore: increment %q: %w", key, err)
	}
	return n, nil
}

// Close closes the underlying Redis client.
func (s *RedisStore) Close() error {
	return s.client.Close()
}

// Client returns the underlying Redis client for advanced use.
func (s *RedisStore) Client() redis.UniversalClient {
	return s.client
}

// Prefix returns the configured key prefix.
func (s *RedisStore) Prefix() string {
	return s.prefix
}

// encode serializes a State into the configured encoding.
func (s *RedisStore) encode(state *golimiter.State) ([]byte, error) {
	switch s.encoding {
	case EncodingGob:
		var buf bytes.Buffer
		if err := gob.NewEncoder(&buf).Encode(state); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	default: // EncodingJSON
		return json.Marshal(state)
	}
}

// decode deserializes a State from the configured encoding.
//
// Values written by Increment are plain Redis integers (kept native so the
// fast INCR path works and operators can inspect counters directly). Such
// values are transparently wrapped into a State{Count: n} so a counter created
// via Increment can be read back with Get — mirroring MemoryStore semantics
// where both operations share the same key space.
func (s *RedisStore) decode(raw []byte) (*golimiter.State, error) {
	raw = bytes.TrimSpace(raw)
	// Plain counter value (written by Increment)? Fast path first.
	if n, err := strconv.ParseInt(string(raw), 10, 64); err == nil {
		return &golimiter.State{Count: n}, nil
	}

	state := &golimiter.State{}
	switch s.encoding {
	case EncodingGob:
		if err := gob.NewDecoder(bytes.NewReader(raw)).Decode(state); err != nil {
			return nil, err
		}
	default: // EncodingJSON
		if err := json.Unmarshal(raw, state); err != nil {
			return nil, err
		}
	}
	return state, nil
}
