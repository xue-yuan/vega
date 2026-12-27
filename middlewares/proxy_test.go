package middlewares

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

func clientIP(t *testing.T, header string) string {
	t.Helper()

	app := fiber.New(fiber.Config{
		TrustProxy:         true,
		TrustProxyConfig:   TrustedProxyConfig(),
		EnableIPValidation: true,
		ProxyHeader:        fiber.HeaderXForwardedFor,
	})
	app.Get("/", func(c fiber.Ctx) error { return c.SendString(c.IP()) })

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(fiber.HeaderXForwardedFor, header)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	return string(body)
}

func TestProxyHeaderIsReadWhenNoProxiesAreListed(t *testing.T) {
	t.Setenv("TRUSTED_PROXIES", "")

	if got := clientIP(t, "203.0.113.7, 10.0.0.1"); got != "203.0.113.7" {
		t.Errorf("Expected the client IP from the proxy header, got %q", got)
	}
}

func TestProxyHeaderIsIgnoredFromUntrustedSources(t *testing.T) {
	// app.Test connects from 0.0.0.0, which is outside this range.
	t.Setenv("TRUSTED_PROXIES", "173.245.48.0/20")

	if got := clientIP(t, "203.0.113.7"); got == "203.0.113.7" {
		t.Error("A spoofed header from an untrusted source must not set the client IP")
	}
}

func TestRedisStorageFallsBackToMemoryWhenRedisFails(t *testing.T) {
	// Nothing listens on port 1, so every command fails fast.
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 100 * time.Millisecond, MaxRetries: -1})
	t.Cleanup(func() { client.Close() })

	store := &redisStorage{client: client, prefix: "test:", fallback: newMemoryStorage()}

	if err := store.Set("k", []byte("3"), time.Minute); err != nil {
		t.Fatalf("Set must not surface a Redis failure, got %v", err)
	}
	got, err := store.Get("k")
	if err != nil || string(got) != "3" {
		t.Fatalf("Expected the counter from the memory fallback, got %q (%v)", got, err)
	}
	if err := store.Delete("k"); err != nil {
		t.Fatalf("Delete must not surface a Redis failure, got %v", err)
	}
	if got, _ := store.Get("k"); got != nil {
		t.Errorf("Expected the key gone after Delete, got %q", got)
	}
}

func TestMemoryStorageExpiresAndSweeps(t *testing.T) {
	m := newMemoryStorage()
	m.sweepSize = 2
	ctx := context.Background()

	_ = m.SetWithContext(ctx, "old", []byte("x"), time.Nanosecond)
	time.Sleep(time.Millisecond)
	if got, _ := m.GetWithContext(ctx, "old"); got != nil {
		t.Errorf("Expected an expired entry to read as missing, got %q", got)
	}

	_ = m.SetWithContext(ctx, "a", []byte("1"), time.Nanosecond)
	_ = m.SetWithContext(ctx, "b", []byte("1"), time.Nanosecond)
	time.Sleep(time.Millisecond)
	_ = m.SetWithContext(ctx, "c", []byte("1"), time.Minute)

	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.data["a"]; ok {
		t.Error("Expected expired entries to be swept once the map grew")
	}
	if _, ok := m.data["c"]; !ok {
		t.Error("Expected the live entry to survive the sweep")
	}
}
