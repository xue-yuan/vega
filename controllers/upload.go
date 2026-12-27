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
	"vega/uploadstore"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

const (
	defaultMaxUploadBytes = 5 * 1024 * 1024
	defaultQuota          = 50 * 1024 * 1024
	orphanGrace           = 24 * time.Hour
	janitorInterval       = 6 * time.Hour

	// fiberDefaultBodyLimit is what Fiber enforces when no BodyLimit is set.
	fiberDefaultBodyLimit = 4 * 1024 * 1024
	// multipartOverhead leaves room for the form boundary and part headers
	// around an image of exactly the maximum size.
	multipartOverhead = 64 * 1024
)

// uploadMaxBytes caps a single image. Serverless hosts limit the whole request
// body (Vercel: 4.5 MB), so there it has to be set below the platform's limit
// or large uploads are rejected before reaching the handler.
func uploadMaxBytes() int64 {
	raw := os.Getenv("UPLOAD_MAX_BYTES")
	if raw == "" {
		return defaultMaxUploadBytes
	}

	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		log.Printf("Warning: invalid UPLOAD_MAX_BYTES=%q, using default %d", raw, int64(defaultMaxUploadBytes))
		return defaultMaxUploadBytes
	}

	return value
}

// RequestBodyLimit is the server-wide body limit. It must exceed the largest
// image plus its multipart framing: left at Fiber's 4 MB default, any upload
// between 4 MB and the 5 MB image limit was refused before the handler ran.
func RequestBodyLimit() int {
	limit := int(uploadMaxBytes()) + multipartOverhead
	if limit < fiberDefaultBodyLimit {
		return fiberDefaultBodyLimit
	}
	return limit
}

// The per-user quota bounds what one account can store; these two bound the
// whole service, so the bill for a storage provider with a free tier cannot run
// past it however many accounts are made. Both default to 0 (no limit).
//
// UPLOAD_TOTAL_QUOTA_BYTES caps everything stored, which is what a provider
// bills monthly. UPLOAD_DAILY_LIMIT caps uploads in any 24 hours, which bounds
// write operations (each upload is one write, plus one delete when the janitor
// sweeps it). Neither touches reads: those are served by the bucket's own
// domain and need limiting at that edge.
func uploadTotalQuotaBytes() int64 { return envNonNegativeInt64("UPLOAD_TOTAL_QUOTA_BYTES") }
func uploadDailyLimit() int64      { return envNonNegativeInt64("UPLOAD_DAILY_LIMIT") }

// CheckUploadLimits rejects a malformed service-wide limit at startup. These
// exist to cap a bill, so a typo must not quietly turn one into "unlimited".
func CheckUploadLimits() error {
	for _, key := range []string{"UPLOAD_TOTAL_QUOTA_BYTES", "UPLOAD_DAILY_LIMIT"} {
		raw := strings.TrimSpace(os.Getenv(key))
		if raw == "" {
			continue
		}
		if value, err := strconv.ParseInt(raw, 10, 64); err != nil || value < 0 {
			return fmt.Errorf("%s=%q: must be a non-negative integer (0 means no limit)", key, raw)
		}
	}
	return nil
}

func envNonNegativeInt64(key string) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return 0
	}

	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < 0 {
		log.Printf("Warning: invalid %s=%q, treating it as unlimited", key, raw)
		return 0
	}

	return value
}

type uploadUsage struct {
	userBytes  int64
	totalBytes int64
	lastDay    int64
}

// serviceLimit returns the status and message to refuse an upload of size
// bytes with, or 0 when the service-wide limits allow it. A limit of 0 is off.
func (u uploadUsage) serviceLimit(size, totalQuota, dailyLimit int64) (int, string) {
	if totalQuota > 0 && u.totalBytes+size > totalQuota {
		return fiber.StatusServiceUnavailable, "Image uploads are paused: the service has reached its storage limit. Links keep working; use an image URL instead."
	}
	if dailyLimit > 0 && u.lastDay >= dailyLimit {
		return fiber.StatusTooManyRequests, "Image uploads are paused for today: the service has reached its daily upload limit. Try again tomorrow, or use an image URL instead."
	}
	return 0, ""
}

func formatMB(bytes int64) string {
	mb := float64(bytes) / (1024 * 1024)
	if mb == float64(int64(mb)) {
		return fmt.Sprintf("%dMB", int64(mb))
	}
	return fmt.Sprintf("%.1fMB", mb)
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
	if maxBytes := uploadMaxBytes(); file.Size > maxBytes {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "File size exceeds limit of " + formatMB(maxBytes)})
	}

	ext := strings.ToLower(filepath.Ext(file.Filename))
	if !allowedUploadExts[ext] {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid file type. Only PNG, JPG, JPEG, GIF, and WEBP are allowed"})
	}

	quota := uploadQuotaBytes()
	var usage uploadUsage
	if err := config.DB.QueryRow(
		context.Background(),
		`SELECT COALESCE(sum(size_bytes) FILTER (WHERE user_id = $1), 0),
		        COALESCE(sum(size_bytes), 0),
		        count(*) FILTER (WHERE created_at > now() - interval '24 hours')
		   FROM uploads`,
		userID,
	).Scan(&usage.userBytes, &usage.totalBytes, &usage.lastDay); err != nil {
		log.Printf("Failed to read upload usage for %s: %v", userID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to check upload quota"})
	}

	if usage.userBytes+file.Size > quota {
		return c.Status(fiber.StatusRequestEntityTooLarge).JSON(fiber.Map{
			"error": fmt.Sprintf("Upload quota exceeded (%d MB). Delete unused images and try again.", quota/(1024*1024)),
		})
	}

	if status, msg := usage.serviceLimit(file.Size, uploadTotalQuotaBytes(), uploadDailyLimit()); status != 0 {
		log.Printf("Upload refused by service-wide limit: %s", msg)
		return c.Status(status).JSON(fiber.Map{"error": msg})
	}

	randomBytes := make([]byte, 16)
	if _, err := rand.Read(randomBytes); err != nil {
		log.Printf("Failed to generate upload filename: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save file"})
	}

	newFilename := hex.EncodeToString(randomBytes) + ext
	store := uploadstore.Current()
	ctx := context.Background()

	src, err := file.Open()
	if err != nil {
		log.Printf("Failed to read uploaded file: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save file"})
	}
	defer src.Close()

	if err := store.Save(ctx, newFilename, src, file.Size); err != nil {
		log.Printf("Failed to save uploaded file: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save file"})
	}

	if _, err := config.DB.Exec(
		ctx,
		"INSERT INTO uploads (filename, user_id, size_bytes) VALUES ($1, $2, $3)",
		newFilename, userID, file.Size,
	); err != nil {
		if delErr := store.Delete(ctx, newFilename); delErr != nil {
			log.Printf("Warning: Failed to remove unrecorded upload %s: %v", newFilename, delErr)
		}
		log.Printf("Failed to record upload: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save file"})
	}

	return c.Status(fiber.StatusCreated).JSON(fiber.Map{
		"url": store.URL(newFilename),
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
		if !removeUploadFile(ctx, filename) {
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
	candidates, err := uploadstore.Current().ListOlderThan(ctx, time.Now().Add(-orphanGrace))
	if err != nil {
		log.Printf("Warning: Failed to list stored uploads: %v", err)
		return 0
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
		if removeUploadFile(ctx, filename) {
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

func removeUploadFile(ctx context.Context, filename string) bool {
	if err := uploadstore.Current().Delete(ctx, filename); err != nil {
		log.Printf("Warning: Failed to delete orphaned upload %s: %v", filename, err)
		return false
	}

	return true
}
