package middlewares

import (
	"context"
	"errors"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"vega/config"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

// redisStorage adapts the go-redis client already used elsewhere to
// fiber.Storage, so the rate limiters keep their counters in Redis instead of
// per-process memory.
//
// Written here rather than pulled from gofiber/storage to avoid a second Redis
// client (and its own pool and config) for the sake of five methods.
//
// The limiter reads a counter, increments it, and writes it back under a
// process-local mutex, so with several instances the accounting is approximate:
// concurrent requests on different instances can interleave and let a few extra
// through. That is a far smaller error than the previous behaviour, where every
// instance enforced the full quota independently and a restart reset it.
//
// Redis failing after startup (an outage, a provider's request quota running
// out) falls back to per-process memory, the same accounting as running without
// Redis at all. The limiter turns any storage error into a failed request, and
// every route is behind one, so an unreachable Redis would otherwise take the
// whole site down with it.
type redisStorage struct {
	client   *redis.Client
	prefix   string
	fallback *memoryStorage

	lastWarning atomic.Int64
}

func newRedisStorage(prefix string) *redisStorage {
	if config.Redis == nil {
		return nil
	}
	return &redisStorage{client: config.Redis, prefix: prefix, fallback: newMemoryStorage()}
}

// redisFailed reports whether err is a real Redis failure (as opposed to a
// missing key), logging it at most once a minute per limiter.
func (s *redisStorage) redisFailed(err error) bool {
	if err == nil || errors.Is(err, redis.Nil) {
		return false
	}

	now := time.Now().Unix()
	if last := s.lastWarning.Load(); now-last >= 60 && s.lastWarning.CompareAndSwap(last, now) {
		log.Printf("Warning: Redis rate limit storage failed, counting %q in memory: %v", s.prefix, err)
	}
	return true
}

func (s *redisStorage) key(key string) string {
	return s.prefix + key
}

func (s *redisStorage) GetWithContext(ctx context.Context, key string) ([]byte, error) {
	if key == "" {
		return nil, nil
	}

	val, err := s.client.Get(ctx, s.key(key)).Bytes()
	if errors.Is(err, redis.Nil) {
		// fiber.Storage contract: a missing key is (nil, nil), not an error.
		return nil, nil
	}
	if s.redisFailed(err) {
		return s.fallback.GetWithContext(ctx, key)
	}

	return val, nil
}

func (s *redisStorage) Get(key string) ([]byte, error) {
	return s.GetWithContext(context.Background(), key)
}

func (s *redisStorage) SetWithContext(ctx context.Context, key string, val []byte, exp time.Duration) error {
	if key == "" || len(val) == 0 {
		return nil
	}
	if err := s.client.Set(ctx, s.key(key), val, exp).Err(); s.redisFailed(err) {
		return s.fallback.SetWithContext(ctx, key, val, exp)
	}
	return nil
}

func (s *redisStorage) Set(key string, val []byte, exp time.Duration) error {
	return s.SetWithContext(context.Background(), key, val, exp)
}

func (s *redisStorage) DeleteWithContext(ctx context.Context, key string) error {
	if key == "" {
		return nil
	}
	_ = s.fallback.DeleteWithContext(ctx, key)
	s.redisFailed(s.client.Del(ctx, s.key(key)).Err())
	return nil
}

func (s *redisStorage) Delete(key string) error {
	return s.DeleteWithContext(context.Background(), key)
}

// ResetWithContext drops every key this storage owns. Scoped by prefix so it
// can never touch the link cache or the session revocation keys sharing the
// database.
func (s *redisStorage) ResetWithContext(ctx context.Context) error {
	iter := s.client.Scan(ctx, 0, s.prefix+"*", 100).Iterator()

	keys := []string{}
	for iter.Next(ctx) {
		keys = append(keys, iter.Val())
	}
	if err := iter.Err(); err != nil {
		return err
	}
	if len(keys) == 0 {
		return nil
	}

	return s.client.Del(ctx, keys...).Err()
}

func (s *redisStorage) Reset() error {
	return s.ResetWithContext(context.Background())
}

// Close is a no-op: the client is owned by config and closed at shutdown.
func (s *redisStorage) Close() error { return nil }

// limiterStorage returns shared storage for a limiter, or nil to fall back to
// the in-memory default when Redis is unavailable. Returning a typed nil here
// would be a bug — the limiter checks the interface against nil — hence the
// explicit conversion.
func limiterStorage(name string) fiber.Storage {
	store := newRedisStorage("ratelimit:" + name + ":")
	if store == nil {
		log.Printf("Warning: Redis unavailable, %q rate limit is per-process and resets on restart", name)
		return nil
	}
	return store
}

// memoryStorage is the per-process fallback behind redisStorage. Expired
// entries are dropped when read and swept whenever the map has grown, so a
// long Redis outage cannot grow it without bound.
type memoryStorage struct {
	mu        sync.Mutex
	data      map[string]memoryEntry
	sweepSize int
}

type memoryEntry struct {
	val     []byte
	expires time.Time
}

func newMemoryStorage() *memoryStorage {
	return &memoryStorage{data: map[string]memoryEntry{}, sweepSize: 1024}
}

func (m *memoryStorage) GetWithContext(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	entry, ok := m.data[key]
	if !ok {
		return nil, nil
	}
	if !entry.expires.IsZero() && time.Now().After(entry.expires) {
		delete(m.data, key)
		return nil, nil
	}
	return entry.val, nil
}

func (m *memoryStorage) SetWithContext(_ context.Context, key string, val []byte, exp time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if len(m.data) >= m.sweepSize {
		now := time.Now()
		for k, e := range m.data {
			if !e.expires.IsZero() && now.After(e.expires) {
				delete(m.data, k)
			}
		}
		// Sweep again only after the live set doubles, so a map full of
		// unexpired keys is not rescanned on every write.
		m.sweepSize = max(1024, 2*len(m.data))
	}

	entry := memoryEntry{val: append([]byte(nil), val...)}
	if exp > 0 {
		entry.expires = time.Now().Add(exp)
	}
	m.data[key] = entry
	return nil
}

func (m *memoryStorage) DeleteWithContext(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}
