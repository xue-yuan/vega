package controllers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"vega-backend/clicklog"
	"vega-backend/config"
	"vega-backend/models"
	"vega-backend/utils"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

func CreateShortLink(c fiber.Ctx) error {
	var req models.CreateLinkRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}

	req.OriginalURL = strings.TrimSpace(req.OriginalURL)
	if req.OriginalURL == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Original URL is required"})
	}
	if !isValidURL(req.OriginalURL) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Original URL must start with http:// or https://"})
	}

	if req.FallbackURL != nil && *req.FallbackURL != "" && !isValidURL(*req.FallbackURL) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Fallback URL must start with http:// or https://"})
	}
	if req.IOSURL != nil && *req.IOSURL != "" && !isValidURL(*req.IOSURL) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "iOS URL must start with http:// or https://"})
	}
	if req.AndroidURL != nil && *req.AndroidURL != "" && !isValidURL(*req.AndroidURL) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Android URL must start with http:// or https://"})
	}
	if req.DesktopURL != nil && *req.DesktopURL != "" && !isValidURL(*req.DesktopURL) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Desktop URL must start with http:// or https://"})
	}

	if req.IsABTest {
		for i := range req.ABDestinations {
			dest := &req.ABDestinations[i]
			dest.URL = strings.TrimSpace(dest.URL)
			if dest.URL == "" {
				continue
			}
			if !isValidURL(dest.URL) {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "A/B testing destination URL must start with http:// or https://"})
			}
			if dest.Weight <= 0 {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "A/B testing destination weight must be greater than 0"})
			}
		}
	}

	if req.IsGeoTargeted {
		for i := range req.GeoRules {
			rule := &req.GeoRules[i]
			rule.URL = strings.TrimSpace(rule.URL)
			rule.CountryCode = strings.TrimSpace(rule.CountryCode)
			if rule.URL == "" || rule.CountryCode == "" {
				continue
			}
			if !isValidURL(rule.URL) {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Geo rule URL must start with http:// or https://"})
			}
			if len(rule.CountryCode) != 2 {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Geo rule country code must be exactly 2 characters (ISO 3166-1 alpha-2)"})
			}
		}
	}

	var userID *string
	if val := c.Locals("user_id"); val != nil {
		uid := val.(string)
		userID = &uid
	}

	var hash string
	var passwordHash *string

	if req.Password != nil && *req.Password != "" {
		if userID == nil {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "Only registered members can password-protect links"})
		}
		hashed, err := bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to encrypt password"})
		}
		hStr := string(hashed)
		passwordHash = &hStr
	}

	if userID == nil {
		retries := 10
		for i := 0; i < retries; i++ {
			h, err := utils.GenerateRandomHash(7)
			if err != nil {
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to generate link hash"})
			}
			var existsID int
			err = config.DB.QueryRow(
				context.Background(),
				"SELECT id FROM short_links WHERE hash = $1 AND user_id IS NULL",
				h,
			).Scan(&existsID)

			if errors.Is(err, pgx.ErrNoRows) {
				hash = h
				break
			}
		}
		if hash == "" {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Hash generation collision limit reached"})
		}
	} else {
		if req.CustomHash != nil && *req.CustomHash != "" {
			custom := strings.TrimSpace(*req.CustomHash)
			custom = strings.ReplaceAll(custom, "/", "")
			custom = strings.ReplaceAll(custom, "?", "")
			custom = strings.ReplaceAll(custom, "#", "")

			if custom == "" {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid custom hash"})
			}

			var existsID int
			err := config.DB.QueryRow(
				context.Background(),
				"SELECT id FROM short_links WHERE hash = $1 AND user_id = $2",
				custom, *userID,
			).Scan(&existsID)

			if err == nil {
				return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "You have already used this custom hash"})
			} else if !errors.Is(err, pgx.ErrNoRows) {
				log.Printf("DB error checking custom hash: %v", err)
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
			}
			hash = custom
		} else {
			retries := 10
			for i := 0; i < retries; i++ {
				h, err := utils.GenerateRandomHash(7)
				if err != nil {
					return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to generate link hash"})
				}
				var existsID int
				err = config.DB.QueryRow(
					context.Background(),
					"SELECT id FROM short_links WHERE hash = $1 AND user_id = $2",
					h, *userID,
				).Scan(&existsID)

				if errors.Is(err, pgx.ErrNoRows) {
					hash = h
					break
				}
			}
			if hash == "" {
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Hash generation collision limit reached"})
			}
		}
	}

	var ogTitle, ogDescription, ogImage *string
	var expiresAt *time.Time
	var isOneTime bool
	var fallbackURL *string
	var isABTest bool
	var iosURL, androidURL, desktopURL *string
	var isGeoTargeted bool

	if userID != nil {
		ogTitle = req.OGTitle
		ogDescription = req.OGDescription
		ogImage = req.OGImage
		expiresAt = req.ExpiresAt
		isOneTime = req.IsOneTime
		fallbackURL = req.FallbackURL
		isABTest = req.IsABTest
		iosURL = req.IOSURL
		androidURL = req.AndroidURL
		desktopURL = req.DesktopURL
		isGeoTargeted = req.IsGeoTargeted
	}

	tx, err := config.DB.Begin(context.Background())
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Transaction start error"})
	}
	defer tx.Rollback(context.Background())

	var link models.ShortLink
	err = tx.QueryRow(
		context.Background(),
		`INSERT INTO short_links (original_url, hash, user_id, password_hash, og_title, og_description, og_image, expires_at, is_one_time, fallback_url, is_ab_test, ios_url, android_url, desktop_url, is_geo_targeted)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		 RETURNING id, original_url, hash, user_id, password_hash IS NOT NULL, og_title, og_description, og_image, expires_at, is_one_time, is_active, fallback_url, is_ab_test, ios_url, android_url, desktop_url, is_geo_targeted, created_at`,
		req.OriginalURL, hash, userID, passwordHash, ogTitle, ogDescription, ogImage, expiresAt, isOneTime, fallbackURL, isABTest, iosURL, androidURL, desktopURL, isGeoTargeted,
	).Scan(&link.ID, &link.OriginalURL, &link.Hash, &link.UserID, &link.HasPassword, &link.OGTitle, &link.OGDescription, &link.OGImage, &link.ExpiresAt, &link.IsOneTime, &link.IsActive, &link.FallbackURL, &link.IsABTest, &link.IOSURL, &link.AndroidURL, &link.DesktopURL, &link.IsGeoTargeted, &link.CreatedAt)

	if err != nil {
		log.Printf("Failed to insert short link: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to create short link"})
	}

	if isABTest {
		for _, dest := range req.ABDestinations {
			if dest.URL == "" {
				continue
			}
			var newDest models.ABDestination
			err = tx.QueryRow(
				context.Background(),
				"INSERT INTO link_destinations (link_id, url, weight) VALUES ($1, $2, $3) RETURNING id, link_id, url, weight",
				link.ID, dest.URL, dest.Weight,
			).Scan(&newDest.ID, &newDest.LinkID, &newDest.URL, &newDest.Weight)
			if err != nil {
				log.Printf("Failed to insert AB destination: %v", err)
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save A/B testing destinations"})
			}
			link.ABDestinations = append(link.ABDestinations, newDest)
		}
	}

	if isGeoTargeted {
		for _, rule := range req.GeoRules {
			if rule.URL == "" || rule.CountryCode == "" {
				continue
			}
			var newRule models.GeoRule
			err = tx.QueryRow(
				context.Background(),
				"INSERT INTO link_geo_rules (link_id, country_code, url) VALUES ($1, $2, $3) RETURNING id, link_id, country_code, url",
				link.ID, strings.ToUpper(rule.CountryCode), rule.URL,
			).Scan(&newRule.ID, &newRule.LinkID, &newRule.CountryCode, &newRule.URL)
			if err != nil {
				log.Printf("Failed to insert Geo rule: %v", err)
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save Geo rules"})
			}
			link.GeoRules = append(link.GeoRules, newRule)
		}
	}

	err = tx.Commit(context.Background())
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to commit short link"})
	}

	invalidateLinkCacheByHash(context.Background(), userID, hash)

	return c.Status(fiber.StatusCreated).JSON(link)
}

const (
	defaultLinksPerPage = 20
	maxLinksPerPage     = 100
)

func GetUserShortLinks(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	page := fiber.Query(c, "page", 1)
	if page < 1 {
		page = 1
	}
	limit := fiber.Query(c, "limit", defaultLinksPerPage)
	if limit < 1 {
		limit = defaultLinksPerPage
	}
	limit = min(limit, maxLinksPerPage)

	var total int
	if err := config.DB.QueryRow(
		context.Background(),
		"SELECT count(*) FROM short_links WHERE user_id = $1",
		userID,
	).Scan(&total); err != nil {
		log.Printf("Failed to count user short links: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	rows, err := config.DB.Query(
		context.Background(),
		`SELECT id, original_url, hash, user_id, password_hash IS NOT NULL, og_title, og_description, og_image, expires_at, is_one_time, is_active, fallback_url, is_ab_test, ios_url, android_url, desktop_url, is_geo_targeted, created_at
		 FROM short_links
		 WHERE user_id = $1
		 ORDER BY created_at DESC, id DESC
		 LIMIT $2 OFFSET $3`,
		userID, limit, (page-1)*limit,
	)
	if err != nil {
		log.Printf("Failed to query user short links: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}
	defer rows.Close()

	links := []models.ShortLink{}
	for rows.Next() {
		var link models.ShortLink
		err := rows.Scan(&link.ID, &link.OriginalURL, &link.Hash, &link.UserID, &link.HasPassword, &link.OGTitle, &link.OGDescription, &link.OGImage, &link.ExpiresAt, &link.IsOneTime, &link.IsActive, &link.FallbackURL, &link.IsABTest, &link.IOSURL, &link.AndroidURL, &link.DesktopURL, &link.IsGeoTargeted, &link.CreatedAt)
		if err != nil {
			log.Printf("Row scan error: %v", err)
			continue
		}
		links = append(links, link)
	}

	if len(links) > 0 {
		linkIDs := make([]int, len(links))
		linkMap := make(map[int]*models.ShortLink)
		for i := range links {
			linkIDs[i] = links[i].ID
			links[i].ABDestinations = []models.ABDestination{}
			links[i].GeoRules = []models.GeoRule{}
			linkMap[links[i].ID] = &links[i]
		}

		destRows, err := config.DB.Query(
			context.Background(),
			`SELECT id, link_id, url, weight FROM link_destinations WHERE link_id = ANY($1) ORDER BY id ASC`,
			linkIDs,
		)
		if err == nil {
			defer destRows.Close()
			for destRows.Next() {
				var dest models.ABDestination
				if err := destRows.Scan(&dest.ID, &dest.LinkID, &dest.URL, &dest.Weight); err == nil {
					if l, ok := linkMap[dest.LinkID]; ok {
						l.ABDestinations = append(l.ABDestinations, dest)
					}
				}
			}
		}

		geoRows, err := config.DB.Query(
			context.Background(),
			`SELECT id, link_id, country_code, url FROM link_geo_rules WHERE link_id = ANY($1) ORDER BY id ASC`,
			linkIDs,
		)
		if err == nil {
			defer geoRows.Close()
			for geoRows.Next() {
				var rule models.GeoRule
				if err := geoRows.Scan(&rule.ID, &rule.LinkID, &rule.CountryCode, &rule.URL); err == nil {
					if l, ok := linkMap[rule.LinkID]; ok {
						l.GeoRules = append(l.GeoRules, rule)
					}
				}
			}
		}
	}

	return c.JSON(models.PaginatedLinksResponse{
		Links: links,
		Total: total,
		Page:  page,
		Limit: limit,
	})
}

func UpdateShortLink(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)
	linkID := c.Params("id")

	var req models.UpdateLinkRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}

	if req.FallbackURL != nil && *req.FallbackURL != "" && !isValidURL(*req.FallbackURL) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Fallback URL must start with http:// or https://"})
	}
	if req.IOSURL != nil && *req.IOSURL != "" && !isValidURL(*req.IOSURL) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "iOS URL must start with http:// or https://"})
	}
	if req.AndroidURL != nil && *req.AndroidURL != "" && !isValidURL(*req.AndroidURL) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Android URL must start with http:// or https://"})
	}
	if req.DesktopURL != nil && *req.DesktopURL != "" && !isValidURL(*req.DesktopURL) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Desktop URL must start with http:// or https://"})
	}

	if req.ABDestinations != nil {
		for i := range req.ABDestinations {
			dest := &req.ABDestinations[i]
			dest.URL = strings.TrimSpace(dest.URL)
			if dest.URL == "" {
				continue
			}
			if !isValidURL(dest.URL) {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "A/B testing destination URL must start with http:// or https://"})
			}
			if dest.Weight <= 0 {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "A/B testing destination weight must be greater than 0"})
			}
		}
	}

	if req.GeoRules != nil {
		for i := range req.GeoRules {
			rule := &req.GeoRules[i]
			rule.URL = strings.TrimSpace(rule.URL)
			rule.CountryCode = strings.TrimSpace(rule.CountryCode)
			if rule.URL == "" || rule.CountryCode == "" {
				continue
			}
			if !isValidURL(rule.URL) {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Geo rule URL must start with http:// or https://"})
			}
			if len(rule.CountryCode) != 2 {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Geo rule country code must be exactly 2 characters (ISO 3166-1 alpha-2)"})
			}
		}
	}

	var dbUserID, routeID *string
	var hash string
	err := config.DB.QueryRow(
		context.Background(),
		`SELECT `+linkCacheIdentity+`
		 FROM short_links l
		 LEFT JOIN users u ON u.id = l.user_id
		 WHERE l.id = $1`,
		linkID,
	).Scan(&dbUserID, &routeID, &hash)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Short link not found"})
		}
		log.Printf("Failed to look up link owner: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	if dbUserID == nil || *dbUserID != userID {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "You do not own this link"})
	}

	update := &linkUpdate{}

	if req.ClearPassword {
		update.set("password_hash", nil)
	} else if req.Password != nil && *req.Password != "" {
		hashed, err := bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to encrypt password"})
		}
		update.set("password_hash", string(hashed))
	}

	update.setNullableString("og_title", req.OGTitle)
	update.setNullableString("og_description", req.OGDescription)
	update.setNullableString("og_image", req.OGImage)
	update.setNullableString("fallback_url", req.FallbackURL)
	update.setNullableString("ios_url", req.IOSURL)
	update.setNullableString("android_url", req.AndroidURL)
	update.setNullableString("desktop_url", req.DesktopURL)

	if req.ClearExpiration {
		update.set("expires_at", nil)
	} else if req.ExpiresAt != nil {
		update.set("expires_at", *req.ExpiresAt)
	}

	if req.IsOneTime != nil {
		update.set("is_one_time", *req.IsOneTime)
	}
	if req.IsABTest != nil {
		update.set("is_ab_test", *req.IsABTest)
	}
	if req.IsGeoTargeted != nil {
		update.set("is_geo_targeted", *req.IsGeoTargeted)
	}

	tx, err := config.DB.Begin(context.Background())
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Transaction error"})
	}
	defer tx.Rollback(context.Background())

	if err := update.exec(context.Background(), tx, linkID); err != nil {
		log.Printf("Failed to update link %s: %v", linkID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update short link"})
	}

	if req.IsABTest != nil || req.ABDestinations != nil {
		_, _ = tx.Exec(context.Background(), "DELETE FROM link_destinations WHERE link_id = $1", linkID)
		activeAB := false
		if req.IsABTest != nil {
			activeAB = *req.IsABTest
		} else {
			_ = tx.QueryRow(context.Background(), "SELECT is_ab_test FROM short_links WHERE id = $1", linkID).Scan(&activeAB)
		}
		if activeAB {
			for _, dest := range req.ABDestinations {
				if dest.URL == "" {
					continue
				}
				_, err = tx.Exec(
					context.Background(),
					"INSERT INTO link_destinations (link_id, url, weight) VALUES ($1, $2, $3)",
					linkID, dest.URL, dest.Weight,
				)
				if err != nil {
					return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update A/B testing destinations"})
				}
			}
		}
	}

	if req.IsGeoTargeted != nil || req.GeoRules != nil {
		_, _ = tx.Exec(context.Background(), "DELETE FROM link_geo_rules WHERE link_id = $1", linkID)
		activeGeo := false
		if req.IsGeoTargeted != nil {
			activeGeo = *req.IsGeoTargeted
		} else {
			_ = tx.QueryRow(context.Background(), "SELECT is_geo_targeted FROM short_links WHERE id = $1", linkID).Scan(&activeGeo)
		}
		if activeGeo {
			for _, rule := range req.GeoRules {
				if rule.URL == "" || rule.CountryCode == "" {
					continue
				}
				_, err = tx.Exec(
					context.Background(),
					"INSERT INTO link_geo_rules (link_id, country_code, url) VALUES ($1, $2, $3)",
					linkID, strings.ToUpper(rule.CountryCode), rule.URL,
				)
				if err != nil {
					return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update Geo rules"})
				}
			}
		}
	}

	err = tx.Commit(context.Background())
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Commit error"})
	}

	if key, ok := cacheKeyFor(dbUserID, routeID, hash); ok {
		invalidateCacheKey(context.Background(), key)
	}

	var link models.ShortLink
	var passwordHash *string
	err = scanShortLink(config.DB.QueryRow(
		context.Background(),
		`SELECT `+shortLinkColumns+` FROM short_links WHERE id = $1`,
		linkID,
	), &link, &passwordHash)

	if err != nil {
		log.Printf("Failed to read back updated link: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Link was updated but could not be loaded"})
	}

	link.HasPassword = passwordHash != nil
	loadLinkRelations(context.Background(), &link)

	return c.JSON(link)
}

func DeleteShortLink(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)
	linkID := c.Params("id")

	var dbUserID, routeID *string
	var hash string
	err := config.DB.QueryRow(
		context.Background(),
		`SELECT `+linkCacheIdentity+`
		 FROM short_links l
		 LEFT JOIN users u ON u.id = l.user_id
		 WHERE l.id = $1`,
		linkID,
	).Scan(&dbUserID, &routeID, &hash)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Short link not found"})
		}
		log.Printf("Failed to look up link owner: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	if dbUserID == nil || *dbUserID != userID {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "You do not own this link"})
	}

	numericLinkID, err := strconv.Atoi(linkID)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid link ID"})
	}

	_, err = config.DB.Exec(context.Background(), "DELETE FROM short_links WHERE id = $1", linkID)
	if err != nil {
		log.Printf("Failed to delete link: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to delete link"})
	}

	if key, ok := cacheKeyFor(dbUserID, routeID, hash); ok {
		invalidateCacheKey(context.Background(), key)
	}

	clicklog.ScheduleDeletion(int32(numericLinkID))

	return c.JSON(fiber.Map{"message": "Short link deleted successfully"})
}
type linkUpdate struct {
	assignments []string
	args        []any
}

func (u *linkUpdate) set(column string, value any) {
	u.args = append(u.args, value)
	u.assignments = append(u.assignments, fmt.Sprintf("%s = $%d", column, len(u.args)))
}

func (u *linkUpdate) setNullableString(column string, value *string) {
	if value == nil {
		return
	}
	if *value == "" {
		u.set(column, nil)
		return
	}
	u.set(column, *value)
}

func (u *linkUpdate) exec(ctx context.Context, tx pgx.Tx, linkID string) error {
	if len(u.assignments) == 0 {
		return nil
	}

	args := append(u.args, linkID)
	query := fmt.Sprintf(
		"UPDATE short_links SET %s WHERE id = $%d",
		strings.Join(u.assignments, ", "), len(args),
	)

	_, err := tx.Exec(ctx, query, args...)
	return err
}

func isValidURL(u string) bool {
	u = strings.TrimSpace(u)
	if u == "" {
		return false
	}
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")
}
