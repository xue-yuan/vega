package main

import (
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/logger"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/gofiber/fiber/v3/middleware/requestid"
	"github.com/gofiber/fiber/v3/middleware/static"
	"github.com/joho/godotenv"

	"vega/clicklog"
	"vega/config"
	"vega/controllers"
	"vega/middlewares"
	"vega/uploadstore"
	"vega/utils"
)

const shutdownTimeout = 15 * time.Second

func main() {
	if err := godotenv.Load(); err != nil {
		log.Println("Warning: .env file not found, using system environment variables")
	}

	config.InitLogging()

	if err := utils.InitJWT(); err != nil {
		log.Fatalf("Failed to initialize JWT signing key: %v", err)
	}

	if err := config.CheckAnalyticsStore(); err != nil {
		log.Fatalf("Invalid analytics configuration: %v", err)
	}

	if err := uploadstore.Init(); err != nil {
		log.Fatalf("Invalid upload storage configuration: %v", err)
	}

	if err := controllers.CheckUploadLimits(); err != nil {
		log.Fatalf("Invalid upload limit configuration: %v", err)
	}

	dbPool := config.InitDB()
	redisClient := config.InitRedis()
	chConn := config.InitClickHouse()

	clicklog.Start()
	controllers.StartUploadJanitor()

	app := buildApp()

	port := os.Getenv("PORT")
	if port == "" {
		port = "8000"
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Printf("Server starting on port %s...", port)
		if err := app.Listen(":" + port); err != nil {
			serverErr <- err
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-serverErr:
		log.Fatalf("Server failed to start: %v", err)
	case sig := <-stop:
		log.Printf("Received %s, shutting down...", sig)
	}

	if err := app.ShutdownWithTimeout(shutdownTimeout); err != nil {
		log.Printf("Warning: Graceful shutdown timed out: %v", err)
	}

	clicklog.Stop()

	if chConn != nil {
		chConn.Close()
	}
	if redisClient != nil {
		redisClient.Close()
	}
	dbPool.Close()

	log.Println("Shutdown complete")
}

func buildApp() *fiber.App {
	proxyHeader := os.Getenv("PROXY_HEADER")
	behindProxy := proxyHeader != ""
	app := fiber.New(fiber.Config{
		AppName:          "Vega Backend",
		TrustProxy:       behindProxy,
		TrustProxyConfig: middlewares.TrustedProxyConfig(),
		ProxyHeader:      proxyHeader,
		// X-Forwarded-For can carry a chain; validation makes c.IP() the first
		// real address in it rather than the raw header.
		EnableIPValidation: behindProxy,
		BodyLimit:          controllers.RequestBodyLimit(),
	})

	app.Use(recover.New())

	app.Use(requestid.New())
	app.Use(logger.New(logger.Config{
		Format: `{"time":"${time}","level":"INFO","msg":"request","request_id":"${requestid}","ip":"${ip}","method":"${method}","path":"${path}","status":${status},"latency":"${latency}","error":"${error}"}` + "\n",
	}))

	app.Get("/healthz", controllers.HandleLiveness)
	app.Get("/readyz", controllers.HandleReadiness)

	app.Use(middlewares.GlobalRateLimit())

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

	// Only local storage is served from here; a bucket serves its own files
	// from S3_PUBLIC_URL.
	if dir, ok := uploadstore.Current().LocalDir(); ok {
		app.Get("/uploads/*", static.New(dir))
	}

	app.Get("/r/:hash", controllers.RedirectNonMember)
	app.Get("/:route_id/:hash", controllers.RedirectMember)
	app.Post(
		"/api/links/:id/verify-password",
		middlewares.VerifyPasswordIPRateLimit(),
		middlewares.VerifyPasswordRateLimit(),
		controllers.VerifyPassword,
	)

	api := app.Group("/api")
	api.Post("/auth/google", controllers.HandleGoogleAuth)
	api.Post("/links", middlewares.OptionalAuth(), middlewares.CreateLinkRateLimit(), controllers.CreateShortLink)
	api.Use(middlewares.AuthRequired())

	api.Post("/upload", controllers.UploadImage)

	api.Post("/auth/logout", controllers.HandleLogout)
	api.Get("/auth/me", controllers.GetCurrentUser)
	api.Put("/auth/profile", controllers.UpdateRouteID)

	api.Get("/links", controllers.GetUserShortLinks)
	// Registered before /links/:id so "import" and "bulk-delete" are not read as
	// link IDs by the parameterised routes below.
	api.Post("/links/import", controllers.ImportLinks)
	api.Post("/links/bulk-delete", controllers.BulkDeleteLinks)
	api.Put("/links/:id", controllers.UpdateShortLink)
	api.Delete("/links/:id", controllers.DeleteShortLink)

	api.Get("/tags", controllers.ListTags)
	api.Post("/tags", controllers.CreateTag)
	api.Put("/tags/:id", controllers.UpdateTag)
	api.Delete("/tags/:id", controllers.DeleteTag)

	api.Get("/folders", controllers.ListFolders)
	api.Post("/folders", controllers.CreateFolder)
	api.Put("/folders/:id", controllers.UpdateFolder)
	api.Delete("/folders/:id", controllers.DeleteFolder)

	api.Get("/domains", controllers.ListDomains)
	api.Post("/domains", controllers.CreateDomain)
	api.Post("/domains/:id/verify", controllers.VerifyDomain)
	api.Delete("/domains/:id", controllers.DeleteDomain)

	api.Get("/account/export", controllers.ExportAccountData)
	api.Delete("/account", controllers.DeleteAccount)

	api.Get("/analytics/:id", controllers.GetLinkAnalytics)
	api.Get("/analytics/:id/export", controllers.ExportLinkAnalytics)

	// Last in the tree on purpose. A custom domain serves links from the root
	// (https://go.acme.com/spring), so this route is a single-segment catch-all
	// and would shadow anything registered after it.
	app.Get("/:hash", controllers.RedirectCustomDomain)

	return app
}
