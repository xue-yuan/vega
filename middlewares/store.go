package middlewares

import (
	"context"
	"errors"
	"log"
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
type redisStorage struct {
	client *redis.Client
	prefix string
}

func newRedisStorage(prefix string) *redisStorage {
	if config.Redis == nil {
		return nil
	}
	return &redisStorage{client: config.Redis, prefix: prefix}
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

	return val, err
}

func (s *redisStorage) Get(key string) ([]byte, error) {
	return s.GetWithContext(context.Background(), key)
}

func (s *redisStorage) SetWithContext(ctx context.Context, key string, val []byte, exp time.Duration) error {
	if key == "" || len(val) == 0 {
		return nil
	}
	return s.client.Set(ctx, s.key(key), val, exp).Err()
}

func (s *redisStorage) Set(key string, val []byte, exp time.Duration) error {
	return s.SetWithContext(context.Background(), key, val, exp)
}

func (s *redisStorage) DeleteWithContext(ctx context.Context, key string) error {
	if key == "" {
		return nil
	}
	return s.client.Del(ctx, s.key(key)).Err()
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
