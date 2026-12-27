package controllers

import (
	"context"
	"errors"
	"log"
	"regexp"
	"strconv"
	"strings"

	"vega/config"
	"vega/models"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

// Two ways to organise the same list. A folder is exclusive and lives on the
// link row; tags are cross-cutting and live in a join table. Both are scoped to
// one user, so every query in this file carries the owner in its WHERE clause
// rather than trusting an ID from the request.

const (
	maxTagNameLength    = 40
	maxFolderNameLength = 60
	maxTagsPerLink      = 20
)

// Colors the UI knows how to render. Anything else would come back as an
// unstyled chip, so the value is whitelisted instead of stored blindly.
var tagColors = map[string]bool{
	"emerald": true, "sky": true, "violet": true, "amber": true,
	"rose": true, "teal": true, "indigo": true, "neutral": true,
}

const defaultTagColor = "emerald"

// Control characters and the separators used by the CSV importer would make a
// name unreadable or unmatchable, so names are restricted to printable text.
var taxonomyNameRegex = regexp.MustCompile(`^[^\x00-\x1f,;|]+$`)

func normalizeTaxonomyName(raw string, maxLen int) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("name is required")
	}
	if len(name) > maxLen {
		return "", errors.New("name is too long")
	}
	if !taxonomyNameRegex.MatchString(name) {
		return "", errors.New("name may not contain commas, semicolons, pipes or control characters")
	}
	return name, nil
}

func ListTags(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	rows, err := config.DB.Query(
		context.Background(),
		`SELECT t.id, t.name, t.color, t.created_at, count(lt.link_id)
		 FROM tags t
		 LEFT JOIN link_tags lt ON lt.tag_id = t.id
		 WHERE t.user_id = $1
		 GROUP BY t.id
		 ORDER BY lower(t.name) ASC`,
		userID,
	)
	if err != nil {
		log.Printf("Failed to list tags: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}
	defer rows.Close()

	tags := []models.Tag{}
	for rows.Next() {
		var t models.Tag
		if err := rows.Scan(&t.ID, &t.Name, &t.Color, &t.CreatedAt, &t.LinkCount); err != nil {
			log.Printf("Failed to scan tag: %v", err)
			continue
		}
		tags = append(tags, t)
	}

	return c.JSON(fiber.Map{"tags": tags})
}

func CreateTag(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	var req models.TagRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}

	name, err := normalizeTaxonomyName(req.Name, maxTagNameLength)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}

	color := strings.ToLower(strings.TrimSpace(req.Color))
	if !tagColors[color] {
		color = defaultTagColor
	}

	var tag models.Tag
	err = config.DB.QueryRow(
		context.Background(),
		"INSERT INTO tags (user_id, name, color) VALUES ($1, $2, $3) RETURNING id, name, color, created_at",
		userID, name, color,
	).Scan(&tag.ID, &tag.Name, &tag.Color, &tag.CreatedAt)

	if err != nil {
		if isUniqueViolation(err) {
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "You already have a tag with that name"})
		}
		log.Printf("Failed to insert tag: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to create tag"})
	}

	return c.Status(fiber.StatusCreated).JSON(tag)
}

func UpdateTag(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	tagID, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid tag ID"})
	}

	var req models.TagRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}

	name, err := normalizeTaxonomyName(req.Name, maxTagNameLength)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}

	color := strings.ToLower(strings.TrimSpace(req.Color))
	if !tagColors[color] {
		color = defaultTagColor
	}

	var tag models.Tag
	err = config.DB.QueryRow(
		context.Background(),
		"UPDATE tags SET name = $1, color = $2 WHERE id = $3 AND user_id = $4 RETURNING id, name, color, created_at",
		name, color, tagID, userID,
	).Scan(&tag.ID, &tag.Name, &tag.Color, &tag.CreatedAt)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Tag not found"})
		}
		if isUniqueViolation(err) {
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "You already have a tag with that name"})
		}
		log.Printf("Failed to update tag %d: %v", tagID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update tag"})
	}

	return c.JSON(tag)
}

// DeleteTag drops the label. link_tags cascades, so the links themselves are
// untouched — they simply lose the tag.
func DeleteTag(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	tagID, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid tag ID"})
	}

	tag, err := config.DB.Exec(context.Background(), "DELETE FROM tags WHERE id = $1 AND user_id = $2", tagID, userID)
	if err != nil {
		log.Printf("Failed to delete tag %d: %v", tagID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to delete tag"})
	}
	if tag.RowsAffected() == 0 {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Tag not found"})
	}

	return c.JSON(fiber.Map{"message": "Tag deleted"})
}

func ListFolders(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	rows, err := config.DB.Query(
		context.Background(),
		`SELECT f.id, f.name, f.created_at, count(l.id)
		 FROM folders f
		 LEFT JOIN short_links l ON l.folder_id = f.id
		 WHERE f.user_id = $1
		 GROUP BY f.id
		 ORDER BY lower(f.name) ASC`,
		userID,
	)
	if err != nil {
		log.Printf("Failed to list folders: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}
	defer rows.Close()

	folders := []models.Folder{}
	for rows.Next() {
		var f models.Folder
		if err := rows.Scan(&f.ID, &f.Name, &f.CreatedAt, &f.LinkCount); err != nil {
			log.Printf("Failed to scan folder: %v", err)
			continue
		}
		folders = append(folders, f)
	}

	return c.JSON(fiber.Map{"folders": folders})
}

func CreateFolder(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	var req models.FolderRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}

	name, err := normalizeTaxonomyName(req.Name, maxFolderNameLength)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}

	var folder models.Folder
	err = config.DB.QueryRow(
		context.Background(),
		"INSERT INTO folders (user_id, name) VALUES ($1, $2) RETURNING id, name, created_at",
		userID, name,
	).Scan(&folder.ID, &folder.Name, &folder.CreatedAt)

	if err != nil {
		if isUniqueViolation(err) {
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "You already have a folder with that name"})
		}
		log.Printf("Failed to insert folder: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to create folder"})
	}

	return c.Status(fiber.StatusCreated).JSON(folder)
}

func UpdateFolder(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	folderID, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid folder ID"})
	}

	var req models.FolderRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}

	name, err := normalizeTaxonomyName(req.Name, maxFolderNameLength)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}

	var folder models.Folder
	err = config.DB.QueryRow(
		context.Background(),
		"UPDATE folders SET name = $1 WHERE id = $2 AND user_id = $3 RETURNING id, name, created_at",
		name, folderID, userID,
	).Scan(&folder.ID, &folder.Name, &folder.CreatedAt)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Folder not found"})
		}
		if isUniqueViolation(err) {
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "You already have a folder with that name"})
		}
		log.Printf("Failed to update folder %d: %v", folderID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update folder"})
	}

	return c.JSON(folder)
}

// DeleteFolder empties rather than cascades: short_links.folder_id is ON DELETE
// SET NULL, so the links drop back to "unfiled" instead of vanishing with the
// folder. Deleting a folder should never be a way to lose links by accident.
func DeleteFolder(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	folderID, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid folder ID"})
	}

	tag, err := config.DB.Exec(context.Background(), "DELETE FROM folders WHERE id = $1 AND user_id = $2", folderID, userID)
	if err != nil {
		log.Printf("Failed to delete folder %d: %v", folderID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to delete folder"})
	}
	if tag.RowsAffected() == 0 {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Folder not found"})
	}

	return c.JSON(fiber.Map{"message": "Folder deleted"})
}

// ownedFolderID confirms the folder belongs to the caller. Returning an error
// rather than silently dropping the value keeps a mistyped ID from filing a
// link somewhere the user cannot see.
func ownedFolderID(ctx context.Context, userID string, folderID int) error {
	var id int
	err := config.DB.QueryRow(ctx, "SELECT id FROM folders WHERE id = $1 AND user_id = $2", folderID, userID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("folder not found")
	}
	return err
}

// ownedTagIDs filters the requested tags down to the ones the caller owns, and
// reports a mismatch instead of quietly applying a subset.
func ownedTagIDs(ctx context.Context, userID string, tagIDs []int) ([]int, error) {
	if len(tagIDs) == 0 {
		return nil, nil
	}
	if len(tagIDs) > maxTagsPerLink {
		return nil, errors.New("a link can carry at most 20 tags")
	}

	rows, err := config.DB.Query(ctx, "SELECT id FROM tags WHERE user_id = $1 AND id = ANY($2)", userID, tagIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	owned := []int{}
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		owned = append(owned, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(owned) != len(dedupeInts(tagIDs)) {
		return nil, errors.New("one or more tags do not exist")
	}

	return owned, nil
}

func dedupeInts(values []int) []int {
	seen := make(map[int]struct{}, len(values))
	out := make([]int, 0, len(values))
	for _, v := range values {
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

// replaceLinkTags rewrites a link's whole tag set inside the caller's
// transaction. Delete-then-insert keeps the operation idempotent and avoids
// diffing two small sets for no benefit.
func replaceLinkTags(ctx context.Context, tx pgx.Tx, linkID int, tagIDs []int) error {
	if _, err := tx.Exec(ctx, "DELETE FROM link_tags WHERE link_id = $1", linkID); err != nil {
		return err
	}

	for _, tagID := range dedupeInts(tagIDs) {
		if _, err := tx.Exec(
			ctx,
			"INSERT INTO link_tags (link_id, tag_id) VALUES ($1, $2) ON CONFLICT DO NOTHING",
			linkID, tagID,
		); err != nil {
			return err
		}
	}

	return nil
}

// loadLinkTags fills in Tags for a page of links with one query, rather than
// one per link.
func loadLinkTags(ctx context.Context, links []*models.ShortLink) {
	if len(links) == 0 {
		return
	}

	byID := make(map[int]*models.ShortLink, len(links))
	ids := make([]int, 0, len(links))
	for _, link := range links {
		link.Tags = []models.Tag{}
		byID[link.ID] = link
		ids = append(ids, link.ID)
	}

	rows, err := config.DB.Query(
		ctx,
		`SELECT lt.link_id, t.id, t.name, t.color, t.created_at
		 FROM link_tags lt
		 JOIN tags t ON t.id = lt.tag_id
		 WHERE lt.link_id = ANY($1)
		 ORDER BY lower(t.name) ASC`,
		ids,
	)
	if err != nil {
		log.Printf("Warning: Failed to load tags for %d link(s): %v", len(links), err)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var linkID int
		var tag models.Tag
		if err := rows.Scan(&linkID, &tag.ID, &tag.Name, &tag.Color, &tag.CreatedAt); err != nil {
			continue
		}
		if link, ok := byID[linkID]; ok {
			link.Tags = append(link.Tags, tag)
		}
	}
}
