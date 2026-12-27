package controllers

import (
	"context"
	"errors"
	"log"
	"os"
	"regexp"
	"strings"

	"vega/config"
	"vega/models"
	"vega/utils"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"google.golang.org/api/idtoken"
)

var routeIDRegex = regexp.MustCompile(`^[a-z0-9_-]+$`)

func HandleGoogleAuth(c fiber.Ctx) error {
	var req models.GoogleAuthRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}

	googleClientID := os.Getenv("GOOGLE_CLIENT_ID")
	if googleClientID == "" {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Google Client ID is not configured on the server"})
	}

	payload, err := idtoken.Validate(context.Background(), req.Credential, googleClientID)
	if err != nil {
		log.Printf("Google Token validation failed: %v", err)
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Invalid Google credential"})
	}

	googleSubID := payload.Subject
	email, _ := payload.Claims["email"].(string)
	name, _ := payload.Claims["name"].(string)

	if email == "" || name == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Google profile missing email or name"})
	}

	var user models.User
	var routeID *string

	err = config.DB.QueryRow(
		context.Background(),
		"SELECT id, email, name, route_id, created_at FROM users WHERE id = $1",
		googleSubID,
	).Scan(&user.ID, &user.Email, &user.Name, &routeID, &user.CreatedAt)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = config.DB.QueryRow(
				context.Background(),
				"INSERT INTO users (id, email, name) VALUES ($1, $2, $3) RETURNING id, email, name, route_id, created_at",
				googleSubID, email, name,
			).Scan(&user.ID, &user.Email, &user.Name, &routeID, &user.CreatedAt)
			if err != nil {
				log.Printf("Failed to insert user: %v", err)
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to create user account"})
			}
			log.Printf("Created new user: %s (%s)", name, email)
		} else {
			log.Printf("Database error querying user: %v", err)
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
		}
	} else {
		if user.Name != name || user.Email != email {
			_, err = config.DB.Exec(
				context.Background(),
				"UPDATE users SET name = $1, email = $2 WHERE id = $3",
				name, email, googleSubID,
			)
			if err != nil {
				log.Printf("Failed to update user profile: %v", err)
			} else {
				user.Name = name
				user.Email = email
			}
		}
	}

	user.RouteID = routeID

	token, err := utils.GenerateJWT(user.ID, user.Email, user.Name)
	if err != nil {
		log.Printf("Failed to generate JWT: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to generate session"})
	}

	return c.JSON(models.AuthResponse{
		Token: token,
		User:  user,
	})
}

func GetCurrentUser(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	var user models.User
	var routeID *string

	err := config.DB.QueryRow(
		context.Background(),
		"SELECT id, email, name, route_id, created_at FROM users WHERE id = $1",
		userID,
	).Scan(&user.ID, &user.Email, &user.Name, &routeID, &user.CreatedAt)

	if err != nil {
		// Only a genuinely missing row is a 404. Reporting a database outage as
		// "User not found" makes the SPA look like the account was deleted.
		if errors.Is(err, pgx.ErrNoRows) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "User not found"})
		}
		log.Printf("Failed to load current user %s: %v", userID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	user.RouteID = routeID
	return c.JSON(user)
}

func UpdateRouteID(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	var req models.UpdateProfileRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}

	cleanRouteID := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(req.RouteID), "@"))

	if cleanRouteID != strings.ToLower(cleanRouteID) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Route ID must be lowercase",
		})
	}

	if !routeIDRegex.MatchString(cleanRouteID) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Route ID can only contain lowercase letters, numbers, underscores, and hyphens",
		})
	}

	if len(cleanRouteID) < 3 || len(cleanRouteID) > 30 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Route ID must be between 3 and 30 characters",
		})
	}

	var oldRouteID *string
	if err := config.DB.QueryRow(
		context.Background(),
		"SELECT route_id FROM users WHERE id = $1",
		userID,
	).Scan(&oldRouteID); err != nil {
		log.Printf("DB error reading current route ID: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	var existingUserID string
	err := config.DB.QueryRow(
		context.Background(),
		"SELECT id FROM users WHERE route_id = $1 AND id != $2",
		cleanRouteID, userID,
	).Scan(&existingUserID)

	if err == nil {
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{
			"error": "This route ID is already taken",
		})
	} else if !errors.Is(err, pgx.ErrNoRows) {
		log.Printf("DB error checking route ID: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	_, err = config.DB.Exec(
		context.Background(),
		"UPDATE users SET route_id = $1 WHERE id = $2",
		cleanRouteID, userID,
	)
	if err != nil {
		log.Printf("Failed to update route ID: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update route ID"})
	}

	if oldRouteID != nil && *oldRouteID != cleanRouteID {
		invalidateRouteCache(context.Background(), userID, *oldRouteID)
	}

	var user models.User
	var routeID *string
	if err := config.DB.QueryRow(
		context.Background(),
		"SELECT id, email, name, route_id, created_at FROM users WHERE id = $1",
		userID,
	).Scan(&user.ID, &user.Email, &user.Name, &routeID, &user.CreatedAt); err != nil {
		// The write already succeeded, so report that rather than a failure the
		// caller would retry.
		log.Printf("Route ID updated but the user could not be reloaded: %v", err)
		return c.JSON(models.User{ID: userID, RouteID: &cleanRouteID})
	}

	user.RouteID = routeID
	return c.JSON(user)
}
