package controllers

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vega/clicklog"
	"vega/config"
	"vega/models"
	"vega/session"
	"vega/utils"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

// GDPR gives people two rights this file implements: portability (take
// everything you hold on me) and erasure (delete it). Both have to be complete
// to be worth anything, which is why the export walks every table the account
// touches and the delete removes the links explicitly rather than relying on
// the foreign keys.

// deleteConfirmation is required in the request body. An account deletion
// reached by a mis-click is not recoverable.
const deleteConfirmation = "DELETE"

type deleteAccountRequest struct {
	Confirm string `json:"confirm"`
}

// ExportAccountData returns everything the account owns as one JSON document,
// served as a download rather than an API response.
func ExportAccountData(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)
	ctx := context.Background()

	export := models.AccountExport{
		ExportedAt: time.Now().UTC(),
		Links:      []models.ShortLink{},
		Tags:       []models.Tag{},
		Folders:    []models.Folder{},
		Domains:    []models.CustomDomain{},
		Uploads:    []models.UploadRecord{},
	}

	var routeID *string
	if err := config.DB.QueryRow(
		ctx,
		"SELECT id, email, name, route_id, created_at FROM users WHERE id = $1",
		userID,
	).Scan(&export.User.ID, &export.User.Email, &export.User.Name, &routeID, &export.User.CreatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "User not found"})
		}
		log.Printf("Failed to read user for export: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}
	export.User.RouteID = routeID

	links, err := allLinksForUser(ctx, userID)
	if err != nil {
		log.Printf("Failed to read links for export: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}
	export.Links = links

	tagRows, err := config.DB.Query(ctx, "SELECT id, name, color, created_at FROM tags WHERE user_id = $1 ORDER BY id", userID)
	if err == nil {
		for tagRows.Next() {
			var t models.Tag
			if err := tagRows.Scan(&t.ID, &t.Name, &t.Color, &t.CreatedAt); err == nil {
				export.Tags = append(export.Tags, t)
			}
		}
		tagRows.Close()
	}

	folderRows, err := config.DB.Query(ctx, "SELECT id, name, created_at FROM folders WHERE user_id = $1 ORDER BY id", userID)
	if err == nil {
		for folderRows.Next() {
			var f models.Folder
			if err := folderRows.Scan(&f.ID, &f.Name, &f.CreatedAt); err == nil {
				export.Folders = append(export.Folders, f)
			}
		}
		folderRows.Close()
	}

	domainRows, err := config.DB.Query(ctx, "SELECT "+domainColumns+" FROM custom_domains WHERE user_id = $1 ORDER BY id", userID)
	if err == nil {
		for domainRows.Next() {
			var d models.CustomDomain
			if err := domainRows.Scan(&d.ID, &d.Domain, &d.VerificationToken, &d.VerifiedAt, &d.CreatedAt); err == nil {
				d.VerificationHost = challengeHost(d.Domain)
				export.Domains = append(export.Domains, d)
			}
		}
		domainRows.Close()
	}

	uploadRows, err := config.DB.Query(ctx, "SELECT filename, size_bytes, created_at FROM uploads WHERE user_id = $1 ORDER BY created_at", userID)
	if err == nil {
		for uploadRows.Next() {
			var u models.UploadRecord
			if err := uploadRows.Scan(&u.Filename, &u.SizeBytes, &u.CreatedAt); err == nil {
				export.Uploads = append(export.Uploads, u)
			}
		}
		uploadRows.Close()
	}

	filename := "vega-account-export-" + export.ExportedAt.Format("2006-01-02") + ".json"
	c.Set("Content-Disposition", `attachment; filename="`+filename+`"`)

	return c.JSON(export)
}

// allLinksForUser reads the account's whole link set with its relations. The
// dashboard list is paginated; an export must not be.
func allLinksForUser(ctx context.Context, userID string) ([]models.ShortLink, error) {
	rows, err := config.DB.Query(
		ctx,
		"SELECT "+shortLinkColumns+" FROM short_links WHERE user_id = $1 ORDER BY id ASC",
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	links := []models.ShortLink{}
	for rows.Next() {
		var link models.ShortLink
		var passwordHash *string
		if err := scanShortLink(rows, &link, &passwordHash); err != nil {
			return nil, err
		}
		// The bcrypt digest is deliberately left out: it is a credential, not
		// personal data the user needs a copy of.
		link.HasPassword = passwordHash != nil
		links = append(links, link)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	hydrateLinkPage(ctx, links)

	return links, nil
}

// DeleteAccount erases the account and everything attached to it.
//
// short_links.user_id is ON DELETE SET NULL, so deleting the user row alone
// would not remove the links — it would orphan them into the anonymous /r/
// namespace, still live and no longer attached to anyone. They are deleted
// explicitly first.
func DeleteAccount(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)
	ctx := context.Background()

	var req deleteAccountRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}
	if strings.TrimSpace(req.Confirm) != deleteConfirmation {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": `Type DELETE to confirm that this account and all of its links should be erased`,
		})
	}

	// Cache keys and filenames have to be collected while the rows still exist.
	linkIDs, cacheKeys, err := linkCacheIdentitiesForUser(ctx, userID)
	if err != nil {
		log.Printf("Failed to collect links for account deletion: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	filenames := []string{}
	uploadRows, err := config.DB.Query(ctx, "SELECT filename FROM uploads WHERE user_id = $1", userID)
	if err == nil {
		for uploadRows.Next() {
			var filename string
			if err := uploadRows.Scan(&filename); err == nil {
				filenames = append(filenames, filename)
			}
		}
		uploadRows.Close()
	}

	tx, err := config.DB.Begin(ctx)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Transaction error"})
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, "DELETE FROM short_links WHERE user_id = $1", userID); err != nil {
		log.Printf("Failed to delete links during account deletion: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to delete account"})
	}

	// tags, folders, custom_domains and uploads are all ON DELETE CASCADE from
	// users, so this one statement takes the rest with it.
	if _, err := tx.Exec(ctx, "DELETE FROM users WHERE id = $1", userID); err != nil {
		log.Printf("Failed to delete user %s: %v", userID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to delete account"})
	}

	if err := tx.Commit(ctx); err != nil {
		log.Printf("Failed to commit account deletion for %s: %v", userID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to delete account"})
	}

	// Everything past this point is cleanup of state outside Postgres. None of
	// it can fail the request: the account is already gone.
	deleteCacheKeys(ctx, cacheKeys...)
	scheduleCacheKeyDeletion(cacheKeys...)

	for _, linkID := range linkIDs {
		clicklog.ScheduleDeletion(int32(linkID))
	}

	for _, filename := range filenames {
		if err := os.Remove(filepath.Join(UploadsDir(), filepath.Base(filename))); err != nil && !os.IsNotExist(err) {
			log.Printf("Warning: Failed to remove upload %s during account deletion: %v", filename, err)
		}
	}

	// The caller's token outlives the row it authenticates, so revoke it rather
	// than leaving a valid bearer for a user that no longer exists.
	if claims, ok := c.Locals("claims").(*utils.Claims); ok && claims != nil {
		expiresAt := time.Now()
		if claims.ExpiresAt != nil {
			expiresAt = claims.ExpiresAt.Time
		}
		if err := session.Revoke(ctx, claims.ID, expiresAt); err != nil && !errors.Is(err, session.ErrRevocationUnavailable) {
			log.Printf("Warning: Failed to revoke token after account deletion: %v", err)
		}
	}

	log.Printf("Deleted account %s (%d links)", userID, len(linkIDs))

	return c.JSON(fiber.Map{
		"message":       "Account deleted",
		"links_deleted": len(linkIDs),
	})
}

func linkCacheIdentitiesForUser(ctx context.Context, userID string) ([]int, []string, error) {
	rows, err := config.DB.Query(
		ctx,
		`SELECT l.id, `+linkCacheIdentity+`
		 `+linkCacheIdentityFrom+`
		 WHERE l.user_id = $1`,
		userID,
	)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	ids := []int{}
	keys := []string{}
	for rows.Next() {
		var id int
		var dbUserID, routeID, domainHost *string
		var hash string
		if err := rows.Scan(&id, &dbUserID, &routeID, &domainHost, &hash); err != nil {
			return nil, nil, err
		}
		ids = append(ids, id)
		if key, ok := cacheKeyFor(dbUserID, routeID, domainHost, hash); ok {
			keys = append(keys, key)
		}
	}

	return ids, keys, rows.Err()
}
