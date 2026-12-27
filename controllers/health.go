package controllers

import (
	"context"
	"time"

	"vega/config"

	"github.com/gofiber/fiber/v3"
)

const healthCheckTimeout = 2 * time.Second

func HandleLiveness(c fiber.Ctx) error {
	return c.JSON(fiber.Map{"status": "ok"})
}

func HandleReadiness(c fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(context.Background(), healthCheckTimeout)
	defer cancel()

	checks := fiber.Map{
		"postgres":   "ok",
		"redis":      "disabled",
		"clickhouse": "disabled",
		// Which database click logs go to, so a deployment that meant to use
		// ClickHouse but is writing to Postgres (or the reverse) shows it here.
		"analytics": config.AnalyticsStore(),
	}
	ready := true

	if config.DB == nil {
		checks["postgres"] = "unavailable"
		ready = false
	} else if err := config.DB.Ping(ctx); err != nil {
		checks["postgres"] = "unavailable"
		ready = false
	}

	if config.Redis != nil {
		if err := config.Redis.Ping(ctx).Err(); err != nil {
			checks["redis"] = "unavailable"
		} else {
			checks["redis"] = "ok"
		}
	}

	if config.CH != nil {
		if err := config.CH.Ping(ctx); err != nil {
			checks["clickhouse"] = "unavailable"
		} else {
			checks["clickhouse"] = "ok"
		}
	}

	status := fiber.StatusOK
	state := "ready"
	if !ready {
		status = fiber.StatusServiceUnavailable
		state = "not ready"
	}

	return c.Status(status).JSON(fiber.Map{"status": state, "checks": checks})
}
