package middlewares

import (
	"log"
	"os"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
)

func envInt(key string, fallback int) int {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}

	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		log.Printf("Warning: invalid %s=%q, using default %d", key, raw, fallback)
		return fallback
	}

	return value
}

func tooManyRequests(message string) fiber.Handler {
	return func(c fiber.Ctx) error {
		return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{"error": message})
	}
}

func GlobalRateLimit() fiber.Handler {
	return limiter.New(limiter.Config{
		Max:          envInt("RATE_LIMIT_GLOBAL_MAX", 600),
		Expiration:   1 * time.Minute,
		Storage:      limiterStorage("global"),
		LimitReached: tooManyRequests("Too many requests, please slow down"),
	})
}

func VerifyPasswordRateLimit() fiber.Handler {
	return limiter.New(limiter.Config{
		Max:        envInt("RATE_LIMIT_VERIFY_PASSWORD_MAX", 15),
		Expiration: 15 * time.Minute,
		Storage:    limiterStorage("pwd-link"),
		KeyGenerator: func(c fiber.Ctx) string {
			return "pwd:link:" + c.IP() + ":" + c.Params("id")
		},
		LimitReached: tooManyRequests("Too many password attempts, please try again later"),
	})
}

func VerifyPasswordIPRateLimit() fiber.Handler {
	return limiter.New(limiter.Config{
		Max:        envInt("RATE_LIMIT_VERIFY_PASSWORD_IP_MAX", 60),
		Expiration: 15 * time.Minute,
		Storage:    limiterStorage("pwd-ip"),
		KeyGenerator: func(c fiber.Ctx) string {
			return "pwd:ip:" + c.IP()
		},
		LimitReached: tooManyRequests("Too many password attempts, please try again later"),
	})
}

func CreateLinkRateLimit() fiber.Handler {
	anonMax := envInt("RATE_LIMIT_CREATE_LINK_ANON_MAX", 20)
	userMax := envInt("RATE_LIMIT_CREATE_LINK_USER_MAX", 200)

	return limiter.New(limiter.Config{
		Max:        anonMax,
		Expiration: 1 * time.Hour,
		Storage:    limiterStorage("create-link"),
		MaxFunc: func(c fiber.Ctx) int {
			if _, ok := c.Locals("user_id").(string); ok {
				return userMax
			}
			return anonMax
		},
		KeyGenerator: func(c fiber.Ctx) string {
			if userID, ok := c.Locals("user_id").(string); ok {
				return "create:user:" + userID
			}
			return "create:ip:" + c.IP()
		},
		LimitReached: tooManyRequests("Link creation quota exceeded, please try again later"),
	})
}
