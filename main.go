package main

import (
	"log"
	"os"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/logger"
	"github.com/gofiber/fiber/v3/middleware/static"
	"github.com/joho/godotenv"

	"vega-backend/config"
	"vega-backend/controllers"
	"vega-backend/middlewares"
)

func main() {
	if err := godotenv.Load(); err != nil {
		log.Println("Warning: .env file not found, using system environment variables")
	}

	dbPool := config.InitDB()
	defer dbPool.Close()

	redisClient := config.InitRedis()
	if redisClient != nil {
		defer redisClient.Close()
	}

	chConn := config.InitClickHouse()
	if chConn != nil {
		defer chConn.Close()
	}

	app := fiber.New(fiber.Config{
		AppName: "Vega Backend",
	})

	app.Use(logger.New())

	frontendURL := os.Getenv("FRONTEND_URL")
	if frontendURL == "" {
		frontendURL = "http://localhost:5173"
	}
	app.Use(cors.New(cors.Config{
		AllowOrigins:     []string{frontendURL},
		AllowHeaders:     []string{"Origin", "Content-Type", "Accept", "Authorization"},
		AllowMethods:     []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowCredentials: true,
	}))

	app.Get("/uploads/*", static.New("./uploads"))

	app.Get("/r/:hash", controllers.RedirectNonMember)
	app.Get("/:route_id/:hash", controllers.RedirectMember)
	app.Post("/api/links/:id/verify-password", controllers.VerifyPassword)

	api := app.Group("/api")
	api.Post("/auth/google", controllers.HandleGoogleAuth)
	api.Post("/links", middlewares.OptionalAuth(), controllers.CreateShortLink)
	api.Use(middlewares.AuthRequired())

	api.Post("/upload", controllers.UploadImage)

	api.Get("/auth/me", controllers.GetCurrentUser)
	api.Put("/auth/profile", controllers.UpdateRouteID)

	api.Get("/links", controllers.GetUserShortLinks)
	api.Put("/links/:id", controllers.UpdateShortLink)
	api.Delete("/links/:id", controllers.DeleteShortLink)

	api.Get("/analytics/:id", controllers.GetLinkAnalytics)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8000"
	}

	log.Printf("Server starting on port %s...", port)
	if err := app.Listen(":" + port); err != nil {
		log.Fatalf("Server failed to start: %v", err)
	}
}
