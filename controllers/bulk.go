package controllers

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log"
	"strconv"
	"strings"
	"time"

	"vega/clicklog"
	"vega/config"
	"vega/models"
	"vega/utils"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

const (
	// A bounded import keeps one request from holding a connection for minutes
	// and makes the failure report something a human can still read.
	maxImportRows  = 500
	maxImportBytes = 2 * 1024 * 1024

	maxBulkDeleteIDs = 500
)

// importColumns maps the header names accepted for each field. Spreadsheets
// exported from other shorteners disagree on naming, and rejecting a file over
// a column called "destination" instead of "url" helps nobody.
var importColumns = map[string]string{
	"url": "url", "original_url": "url", "destination": "url", "destination_url": "url", "long_url": "url",
	"hash": "hash", "path": "hash", "slug": "hash", "custom_hash": "hash", "short_path": "hash",
	"title": "title", "og_title": "title", "name": "title",
	"description": "description", "og_description": "description",
	"expires_at": "expires_at", "expiry": "expires_at", "expires": "expires_at",
	"tags": "tags", "labels": "tags",
	"folder": "folder", "group": "folder", "campaign": "folder",
	"domain": "domain", "custom_domain": "domain",
}

// Layouts accepted for the expiry column, most specific first.
var importDateLayouts = []string{
	time.RFC3339,
	"2006-01-02 15:04:05",
	"2006-01-02 15:04",
	"2006-01-02",
}

type importRow struct {
	number int
	values map[string]string
}

// ImportLinks creates many links from a CSV upload. Rows are independent: one
// bad destination reports its own error and the rest of the file still lands,
// because re-uploading a 400-row file to fix row 12 is not a workflow.
func ImportLinks(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	reader, err := importBody(c)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}

	rows, err := parseImportCSV(reader)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}

	ctx := context.Background()

	// Names are resolved once for the whole file, so a hundred rows tagged
	// "launch" cost one lookup rather than a hundred.
	tagCache := map[string]int{}
	folderCache := map[string]int{}
	domainCache, err := verifiedDomainsByHost(ctx, userID)
	if err != nil {
		log.Printf("Failed to load domains for import: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	response := models.ImportLinksResponse{Links: []models.ShortLink{}, Errors: []models.ImportRowError{}}

	for _, row := range rows {
		link, err := importOneRow(ctx, userID, row, tagCache, folderCache, domainCache)
		if err != nil {
			response.Skipped++
			response.Errors = append(response.Errors, models.ImportRowError{
				Row:     row.number,
				URL:     row.values["url"],
				Message: err.Error(),
			})
			continue
		}

		response.Created++
		response.Links = append(response.Links, link)
	}

	return c.JSON(response)
}

// importBody accepts either a multipart upload or a raw CSV body, so the
// endpoint works from the dashboard's file picker and from curl.
func importBody(c fiber.Ctx) (io.Reader, error) {
	if file, err := c.FormFile("file"); err == nil {
		if file.Size > maxImportBytes {
			return nil, errors.New("CSV file is too large (2 MB maximum)")
		}
		opened, err := file.Open()
		if err != nil {
			return nil, errors.New("could not read the uploaded file")
		}
		return opened, nil
	}

	body := c.Body()
	if len(body) == 0 {
		return nil, errors.New("upload a CSV file, or send the CSV as the request body")
	}
	if len(body) > maxImportBytes {
		return nil, errors.New("CSV file is too large (2 MB maximum)")
	}

	return strings.NewReader(string(body)), nil
}

func parseImportCSV(r io.Reader) ([]importRow, error) {
	reader := csv.NewReader(r)
	reader.TrimLeadingSpace = true
	// Rows are read individually so a ragged file reports the offending line
	// instead of failing the whole upload.
	reader.FieldsPerRecord = -1

	header, err := reader.Read()
	if err != nil {
		return nil, errors.New("the CSV file is empty or unreadable")
	}

	// A byte-order mark on the first header cell is what Excel leaves behind,
	// and it would make the "url" column unrecognisable.
	if len(header) > 0 {
		header[0] = strings.TrimPrefix(header[0], "\ufeff")
	}

	fields := make([]string, len(header))
	hasURL := false
	for i, name := range header {
		canonical := importColumns[strings.ToLower(strings.TrimSpace(name))]
		fields[i] = canonical
		if canonical == "url" {
			hasURL = true
		}
	}

	if !hasURL {
		return nil, errors.New("the CSV needs a header row with at least a \"url\" column")
	}

	rows := []importRow{}
	for lineNumber := 2; ; lineNumber++ {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("could not parse line %d of the CSV", lineNumber)
		}

		values := map[string]string{}
		for i, value := range record {
			if i >= len(fields) || fields[i] == "" {
				continue
			}
			values[fields[i]] = strings.TrimSpace(value)
		}

		if values["url"] == "" {
			continue
		}

		rows = append(rows, importRow{number: lineNumber, values: values})
		if len(rows) > maxImportRows {
			return nil, fmt.Errorf("the CSV has more than %d rows; split it into smaller files", maxImportRows)
		}
	}

	if len(rows) == 0 {
		return nil, errors.New("the CSV has no rows with a URL")
	}

	return rows, nil
}

func importOneRow(
	ctx context.Context,
	userID string,
	row importRow,
	tagCache, folderCache map[string]int,
	domainCache map[string]int,
) (models.ShortLink, error) {
	var link models.ShortLink

	destination := row.values["url"]
	if err := validateDestinations(ctx, urlField{Label: "Destination URL", URL: destination}); err != nil {
		return link, err
	}

	customHash := row.values["hash"]
	if customHash != "" && !customHashRegex.MatchString(customHash) {
		return link, errors.New("path may only contain letters, numbers, hyphens and underscores")
	}

	var expiresAt *time.Time
	if raw := row.values["expires_at"]; raw != "" {
		parsed, err := parseImportDate(raw)
		if err != nil {
			return link, err
		}
		expiresAt = &parsed
	}

	var domainID *int
	if host := normalizeDomain(row.values["domain"]); host != "" {
		id, ok := domainCache[host]
		if !ok {
			return link, fmt.Errorf("%s is not one of your verified domains", host)
		}
		domainID = &id
	}

	var folderID *int
	if name := row.values["folder"]; name != "" {
		id, err := resolveFolderByName(ctx, userID, name, folderCache)
		if err != nil {
			return link, err
		}
		folderID = &id
	}

	tagIDs := []int{}
	for _, name := range splitImportList(row.values["tags"]) {
		id, err := resolveTagByName(ctx, userID, name, tagCache)
		if err != nil {
			return link, err
		}
		tagIDs = append(tagIDs, id)
	}

	tx, err := config.DB.Begin(ctx)
	if err != nil {
		return link, errors.New("database error")
	}
	defer tx.Rollback(ctx)

	insert := func(hash string) (models.ShortLink, error) {
		var created models.ShortLink
		var passwordHash *string
		err := scanShortLink(tx.QueryRow(
			ctx,
			`INSERT INTO short_links (original_url, hash, user_id, og_title, og_description, expires_at, domain_id, folder_id)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			 ON CONFLICT DO NOTHING
			 RETURNING `+shortLinkColumns,
			destination, hash, userID,
			nullableString(row.values["title"]), nullableString(row.values["description"]),
			expiresAt, domainID, folderID,
		), &created, &passwordHash)
		return created, err
	}

	if customHash != "" {
		link, err = insert(customHash)
		if errors.Is(err, pgx.ErrNoRows) {
			return link, fmt.Errorf("the path %q is already taken", customHash)
		}
		if err != nil {
			log.Printf("Import insert failed: %v", err)
			return link, errors.New("could not create this link")
		}
	} else {
		link, err = insertWithGeneratedHash(insert)
		if err != nil {
			return link, err
		}
	}

	if len(tagIDs) > 0 {
		if err := replaceLinkTags(ctx, tx, link.ID, tagIDs); err != nil {
			log.Printf("Import failed to attach tags: %v", err)
			return link, errors.New("could not attach tags to this link")
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return link, errors.New("could not save this link")
	}

	var domainHost *string
	if domainID != nil {
		for host, id := range domainCache {
			if id == *domainID {
				h := host
				domainHost = &h
				break
			}
		}
	}
	link.Domain = domainHost
	invalidateLinkCacheByHash(ctx, &userID, domainHost, link.Hash)
	loadLinkTags(ctx, []*models.ShortLink{&link})

	return link, nil
}

// insertWithGeneratedHash retries against the unique index rather than checking
// first, matching how CreateShortLink allocates a hash.
func insertWithGeneratedHash(insert func(string) (models.ShortLink, error)) (models.ShortLink, error) {
	var link models.ShortLink

	for range hashGenerationAttempts {
		candidate, err := utils.GenerateRandomHash(generatedHashLength)
		if err != nil {
			return link, errors.New("could not generate a link hash")
		}

		link, err = insert(candidate)
		if err == nil {
			return link, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			log.Printf("Import insert failed: %v", err)
			return link, errors.New("could not create this link")
		}
	}

	return link, errors.New("could not find a free link hash")
}

func parseImportDate(raw string) (time.Time, error) {
	for _, layout := range importDateLayouts {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a date this importer understands (try 2026-12-31 or an RFC 3339 timestamp)", raw)
}

// splitImportList accepts the three separators a spreadsheet is likely to
// produce inside a single cell.
func splitImportList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}

	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ';' || r == '|' || r == ','
	})

	names := []string{}
	for _, part := range parts {
		if name := strings.TrimSpace(part); name != "" {
			names = append(names, name)
		}
	}

	return names
}

func nullableString(value string) *string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return &value
}

// resolveTagByName finds or creates a tag. An import that referenced a tag the
// user had not created yet would otherwise fail on every row.
func resolveTagByName(ctx context.Context, userID, rawName string, cache map[string]int) (int, error) {
	name, err := normalizeTaxonomyName(rawName, maxTagNameLength)
	if err != nil {
		return 0, err
	}

	key := strings.ToLower(name)
	if id, ok := cache[key]; ok {
		return id, nil
	}

	var id int
	err = config.DB.QueryRow(
		ctx,
		`INSERT INTO tags (user_id, name) VALUES ($1, $2)
		 ON CONFLICT (user_id, lower(name)) DO UPDATE SET name = tags.name
		 RETURNING id`,
		userID, name,
	).Scan(&id)
	if err != nil {
		log.Printf("Failed to resolve tag %q during import: %v", name, err)
		return 0, fmt.Errorf("could not create the tag %q", name)
	}

	cache[key] = id
	return id, nil
}

func resolveFolderByName(ctx context.Context, userID, rawName string, cache map[string]int) (int, error) {
	name, err := normalizeTaxonomyName(rawName, maxFolderNameLength)
	if err != nil {
		return 0, err
	}

	key := strings.ToLower(name)
	if id, ok := cache[key]; ok {
		return id, nil
	}

	var id int
	err = config.DB.QueryRow(
		ctx,
		`INSERT INTO folders (user_id, name) VALUES ($1, $2)
		 ON CONFLICT (user_id, lower(name)) DO UPDATE SET name = folders.name
		 RETURNING id`,
		userID, name,
	).Scan(&id)
	if err != nil {
		log.Printf("Failed to resolve folder %q during import: %v", name, err)
		return 0, fmt.Errorf("could not create the folder %q", name)
	}

	cache[key] = id
	return id, nil
}

func verifiedDomainsByHost(ctx context.Context, userID string) (map[string]int, error) {
	rows, err := config.DB.Query(
		ctx,
		"SELECT id, lower(domain) FROM custom_domains WHERE user_id = $1 AND verified_at IS NOT NULL",
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byHost := map[string]int{}
	for rows.Next() {
		var id int
		var host string
		if err := rows.Scan(&id, &host); err != nil {
			return nil, err
		}
		byHost[host] = id
	}

	return byHost, rows.Err()
}

// BulkDeleteLinks removes several links in one statement. Ownership is part of
// the DELETE rather than a separate check, so a mixed list of owned and foreign
// IDs deletes exactly the owned ones instead of failing or over-deleting.
func BulkDeleteLinks(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	var req models.BulkDeleteRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}

	ids := dedupeInts(req.IDs)
	if len(ids) == 0 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Select at least one link to delete"})
	}
	if len(ids) > maxBulkDeleteIDs {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": fmt.Sprintf("Delete at most %d links at a time", maxBulkDeleteIDs),
		})
	}

	ctx := context.Background()

	// The cache keys have to be resolved while the rows still exist, but only
	// invalidated once they are gone.
	rows, err := config.DB.Query(
		ctx,
		`SELECT l.id, `+linkCacheIdentity+`
		 `+linkCacheIdentityFrom+`
		 WHERE l.id = ANY($1) AND l.user_id = $2`,
		ids, userID,
	)
	if err != nil {
		log.Printf("Failed to load links for bulk delete: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	owned := []int{}
	keys := []string{}
	for rows.Next() {
		var id int
		var dbUserID, routeID, domainHost *string
		var hash string
		if err := rows.Scan(&id, &dbUserID, &routeID, &domainHost, &hash); err != nil {
			log.Printf("Failed to scan link for bulk delete: %v", err)
			continue
		}
		owned = append(owned, id)
		if key, ok := cacheKeyFor(dbUserID, routeID, domainHost, hash); ok {
			keys = append(keys, key)
		}
	}
	rows.Close()

	if len(owned) == 0 {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "None of those links belong to you"})
	}

	tag, err := config.DB.Exec(ctx, "DELETE FROM short_links WHERE id = ANY($1) AND user_id = $2", owned, userID)
	if err != nil {
		log.Printf("Failed to bulk delete links: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to delete links"})
	}

	deleteCacheKeys(ctx, keys...)
	scheduleCacheKeyDeletion(keys...)

	for _, id := range owned {
		clicklog.ScheduleDeletion(int32(id))
	}

	return c.JSON(fiber.Map{
		"deleted":   tag.RowsAffected(),
		"requested": len(ids),
		"message":   strconv.FormatInt(tag.RowsAffected(), 10) + " link(s) deleted",
	})
}
