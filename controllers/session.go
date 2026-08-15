package controllers

import (
	"context"
	"errors"
	"log"
	"time"

	"vega-backend/session"
	"vega-backend/utils"

	"github.com/gofiber/fiber/v3"
)

func HandleLogout(c fiber.Ctx) error {
	claims, ok := c.Locals("claims").(*utils.Claims)
	if !ok || claims == nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Not authenticated"})
	}

	expiresAt := time.Now()
	if claims.ExpiresAt != nil {
		expiresAt = claims.ExpiresAt.Time
	}

	if err := session.Revoke(context.Background(), claims.ID, expiresAt); err != nil {
		if errors.Is(err, session.ErrRevocationUnavailable) {
			log.Printf("Warning: Logged out without server-side revocation: %v", err)
			return c.JSON(fiber.Map{"message": "Logged out", "revoked": false})
		}

		log.Printf("Failed to revoke token: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to log out"})
	}

	return c.JSON(fiber.Map{"message": "Logged out", "revoked": true})
}
