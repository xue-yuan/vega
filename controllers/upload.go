package controllers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"vega/config"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

const (
	defaultUploadsDir = "./uploads"
	maxUploadBytes    = 5 * 1024 * 1024
	defaultQuota      = 50 * 1024 * 1024
	orphanGrace       = 24 * time.Hour
	janitorInterval   = 6 * time.Hour
)

// UploadsDir is where OG images are written and served from. It is local disk,
// so a multi-instance or ephemeral deployment must point UPLOADS_DIR at shared
// storage — otherwise an image uploaded on one instance 404s on every other,
// and a container rebuild loses them all.
func UploadsDir() string {
	if dir := strings.TrimSpace(os.Getenv("UPLOADS_DIR")); dir != "" {
		return dir
	}
	return defaultUploadsDir
}

var allowedUploadExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
}

func uploadQuotaBytes() int64 {
	raw := os.Getenv("UPLOAD_QUOTA_BYTES")
	if raw == "" {
		return defaultQuota
	}

	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		log.Printf("Warning: invalid UPLOAD_QUOTA_BYTES=%q, using default %d", raw, int64(defaultQuota))
		return defaultQuota
	}

	return value
}

func UploadImage(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	file, err := c.FormFile("image")
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "No file uploaded"})
	}
	if file.Size > maxUploadBytes {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "File size exceeds limit of 5MB"})
	}

	ext := strings.ToLower(filepath.Ext(file.Filename))
	if !allowedUploadExts[ext] {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid file type. Only PNG, JPG, JPEG, GIF, and WEBP are allowed"})
	}

	quota := uploadQuotaBytes()
	var usedBytes int64
	if err := config.DB.QueryRow(
		context.Background(),
		"SELECT COALESCE(sum(size_bytes), 0) FROM uploads WHERE user_id = $1",
		userID,
	).Scan(&usedBytes); err != nil {
		log.Printf("Failed to read upload usage for %s: %v", userID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to check upload quota"})
	}

	if usedBytes+file.Size > quota {
		return c.Status(fiber.StatusRequestEntityTooLarge).JSON(fiber.Map{
			"error": fmt.Sprintf("Upload quota exceeded (%d MB). Delete unused images and try again.", quota/(1024*1024)),
		})
	}

	if err := os.MkdirAll(UploadsDir(), 0o755); err != nil {
		log.Printf("Failed to create uploads directory: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to prepare upload destination"})
	}

	randomBytes := make([]byte, 16)
	if _, err := rand.Read(randomBytes); err != nil {
		log.Printf("Failed to generate upload filename: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save file"})
	}

	newFilename := hex.EncodeToString(randomBytes) + ext
	destPath := filepath.Join(UploadsDir(), newFilename)
	if err := c.SaveFile(file, destPath); err != nil {
		log.Printf("Failed to save uploaded file: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save file"})
	}

	if _, err := config.DB.Exec(
		context.Background(),
		"INSERT INTO uploads (filename, user_id, size_bytes) VALUES ($1, $2, $3)",
		newFilename, userID, file.Size,
	); err != nil {
		_ = os.Remove(destPath)
		log.Printf("Failed to record upload: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save file"})
	}

	backendURL := os.Getenv("BACKEND_URL")
	if backendURL == "" {
		backendURL = "http://localhost:8000"
	}

	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"url": fmt.Sprintf("%s/uploads/%s", backendURL, newFilename),
	})
}

func StartUploadJanitor() {
	go func() {
		ticker := time.NewTicker(janitorInterval)
		defer ticker.Stop()

		for {
			sweepOrphanedUploads(context.Background())
			<-ticker.C
		}
	}()
}

func sweepOrphanedUploads(ctx context.Context) {
	if config.DB == nil {
		return
	}

	removed := sweepTrackedOrphans(ctx) + sweepUntrackedFiles(ctx)
	if removed > 0 {
		log.Printf("Upload janitor removed %d orphaned file(s)", removed)
	}
}

func sweepTrackedOrphans(ctx context.Context) int {
	rows, err := config.DB.Query(
		ctx,
		`SELECT u.filename
		 FROM uploads u
		 WHERE u.created_at < $1
		   AND NOT EXISTS (
		       SELECT 1 FROM short_links l
		       WHERE l.og_image LIKE '%/uploads/' || u.filename
		   )`,
		time.Now().Add(-orphanGrace),
	)
	if err != nil {
		log.Printf("Warning: Failed to list orphaned uploads: %v", err)
		return 0
	}

	orphans, err := collectStrings(rows)
	if err != nil {
		log.Printf("Warning: Failed to read orphaned uploads: %v", err)
		return 0
	}

	removed := 0
	for _, filename := range orphans {
		if !removeUploadFile(filename) {
			continue
		}
		if _, err := config.DB.Exec(ctx, "DELETE FROM uploads WHERE filename = $1", filename); err != nil {
			log.Printf("Warning: Failed to forget orphaned upload %s: %v", filename, err)
			continue
		}
		removed++
	}

	return removed
}

func sweepUntrackedFiles(ctx context.Context) int {
	entries, err := os.ReadDir(UploadsDir())
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("Warning: Failed to read uploads directory: %v", err)
		}
		return 0
	}

	cutoff := time.Now().Add(-orphanGrace)
	candidates := []string{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		candidates = append(candidates, entry.Name())
	}

	if len(candidates) == 0 {
		return 0
	}

	rows, err := config.DB.Query(
		ctx,
		`SELECT f.filename
		 FROM unnest($1::text[]) AS f(filename)
		 WHERE NOT EXISTS (SELECT 1 FROM uploads u WHERE u.filename = f.filename)
		   AND NOT EXISTS (
		       SELECT 1 FROM short_links l
		       WHERE l.og_image LIKE '%/uploads/' || f.filename
		   )`,
		candidates,
	)
	if err != nil {
		log.Printf("Warning: Failed to check untracked uploads: %v", err)
		return 0
	}

	orphans, err := collectStrings(rows)
	if err != nil {
		log.Printf("Warning: Failed to read untracked uploads: %v", err)
		return 0
	}

	removed := 0
	for _, filename := range orphans {
		if removeUploadFile(filename) {
			removed++
		}
	}

	return removed
}

func collectStrings(rows pgx.Rows) ([]string, error) {
	defer rows.Close()

	values := []string{}
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}

	return values, rows.Err()
}

func removeUploadFile(filename string) bool {
	path := filepath.Join(UploadsDir(), filepath.Base(filename))
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		log.Printf("Warning: Failed to delete orphaned upload %s: %v", filename, err)
		return false
	}

	return true
}
