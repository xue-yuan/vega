package controllers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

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

	return c.Status(fiber.StatusCreated).JSON(link)
}

func GetUserShortLinks(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	rows, err := config.DB.Query(
		context.Background(),
		`SELECT id, original_url, hash, user_id, password_hash IS NOT NULL, og_title, og_description, og_image, expires_at, is_one_time, is_active, fallback_url, is_ab_test, ios_url, android_url, desktop_url, is_geo_targeted, created_at
		 FROM short_links
		 WHERE user_id = $1
		 ORDER BY created_at DESC`,
		userID,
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

	return c.JSON(links)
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

	var dbUserID string
	err := config.DB.QueryRow(
		context.Background(),
		"SELECT user_id FROM short_links WHERE id = $1",
		linkID,
	).Scan(&dbUserID)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Short link not found"})
		}
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	if dbUserID != userID {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "You do not own this link"})
	}

	tx, err := config.DB.Begin(context.Background())
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Transaction error"})
	}
	defer tx.Rollback(context.Background())

	if req.ClearPassword {
		_, err = tx.Exec(context.Background(), "UPDATE short_links SET password_hash = NULL WHERE id = $1", linkID)
	} else if req.Password != nil && *req.Password != "" {
		hashed, err := bcrypt.GenerateFromPassword([]byte(*req.Password), bcrypt.DefaultCost)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to encrypt password"})
		}
		_, err = tx.Exec(context.Background(), "UPDATE short_links SET password_hash = $1 WHERE id = $2", string(hashed), linkID)
	}
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update password"})
	}

	_, err = tx.Exec(
		context.Background(),
		"UPDATE short_links SET og_title = $1, og_description = $2, og_image = $3 WHERE id = $4",
		req.OGTitle, req.OGDescription, req.OGImage, linkID,
	)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update OG tags"})
	}

	if req.ClearExpiration {
		_, err = tx.Exec(context.Background(), "UPDATE short_links SET expires_at = NULL WHERE id = $1", linkID)
	} else if req.ExpiresAt != nil {
		_, err = tx.Exec(context.Background(), "UPDATE short_links SET expires_at = $1 WHERE id = $2", req.ExpiresAt, linkID)
	}
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update expiration date"})
	}

	if req.IsOneTime != nil {
		_, err = tx.Exec(context.Background(), "UPDATE short_links SET is_one_time = $1 WHERE id = $2", *req.IsOneTime, linkID)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update is_one_time status"})
		}
	}
	if req.FallbackURL != nil {
		var fallbackVal *string
		if *req.FallbackURL != "" {
			fallbackVal = req.FallbackURL
		}
		_, err = tx.Exec(context.Background(), "UPDATE short_links SET fallback_url = $1 WHERE id = $2", fallbackVal, linkID)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update fallback URL"})
		}
	}

	if req.IsABTest != nil {
		_, err = tx.Exec(context.Background(), "UPDATE short_links SET is_ab_test = $1 WHERE id = $2", *req.IsABTest, linkID)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update is_ab_test status"})
		}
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

	if req.IOSURL != nil {
		var iosVal *string
		if *req.IOSURL != "" {
			iosVal = req.IOSURL
		}
		_, err = tx.Exec(context.Background(), "UPDATE short_links SET ios_url = $1 WHERE id = $2", iosVal, linkID)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update iOS URL"})
		}
	}
	if req.AndroidURL != nil {
		var androidVal *string
		if *req.AndroidURL != "" {
			androidVal = req.AndroidURL
		}
		_, err = tx.Exec(context.Background(), "UPDATE short_links SET android_url = $1 WHERE id = $2", androidVal, linkID)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update Android URL"})
		}
	}
	if req.DesktopURL != nil {
		var desktopVal *string
		if *req.DesktopURL != "" {
			desktopVal = req.DesktopURL
		}
		_, err = tx.Exec(context.Background(), "UPDATE short_links SET desktop_url = $1 WHERE id = $2", desktopVal, linkID)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update Desktop URL"})
		}
	}

	if req.IsGeoTargeted != nil {
		_, err = tx.Exec(context.Background(), "UPDATE short_links SET is_geo_targeted = $1 WHERE id = $2", *req.IsGeoTargeted, linkID)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update is_geo_targeted status"})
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

	invalidateLinkCache(context.Background(), linkID)

	var link models.ShortLink
	err = config.DB.QueryRow(
		context.Background(),
		`SELECT id, original_url, hash, user_id, password_hash IS NOT NULL, og_title, og_description, og_image, expires_at, is_one_time, is_active, fallback_url, is_ab_test, ios_url, android_url, desktop_url, is_geo_targeted, created_at
		 FROM short_links WHERE id = $1`,
		linkID,
	).Scan(&link.ID, &link.OriginalURL, &link.Hash, &link.UserID, &link.HasPassword, &link.OGTitle, &link.OGDescription, &link.OGImage, &link.ExpiresAt, &link.IsOneTime, &link.IsActive, &link.FallbackURL, &link.IsABTest, &link.IOSURL, &link.AndroidURL, &link.DesktopURL, &link.IsGeoTargeted, &link.CreatedAt)

	link.ABDestinations = []models.ABDestination{}
	link.GeoRules = []models.GeoRule{}

	if link.IsABTest {
		rows, err := config.DB.Query(context.Background(), "SELECT id, link_id, url, weight FROM link_destinations WHERE link_id = $1 ORDER BY id ASC", link.ID)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var dest models.ABDestination
				if err := rows.Scan(&dest.ID, &dest.LinkID, &dest.URL, &dest.Weight); err == nil {
					link.ABDestinations = append(link.ABDestinations, dest)
				}
			}
		}
	}
	if link.IsGeoTargeted {
		rows, err := config.DB.Query(context.Background(), "SELECT id, link_id, country_code, url FROM link_geo_rules WHERE link_id = $1 ORDER BY id ASC", link.ID)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var rule models.GeoRule
				if err := rows.Scan(&rule.ID, &rule.LinkID, &rule.CountryCode, &rule.URL); err == nil {
					link.GeoRules = append(link.GeoRules, rule)
				}
			}
		}
	}

	return c.JSON(link)
}

func DeleteShortLink(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)
	linkID := c.Params("id")

	var dbUserID string
	err := config.DB.QueryRow(
		context.Background(),
		"SELECT user_id FROM short_links WHERE id = $1",
		linkID,
	).Scan(&dbUserID)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Short link not found"})
		}
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	if dbUserID != userID {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "You do not own this link"})
	}

	invalidateLinkCache(context.Background(), linkID)

	_, err = config.DB.Exec(context.Background(), "DELETE FROM short_links WHERE id = $1", linkID)
	if err != nil {
		log.Printf("Failed to delete link: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to delete link"})
	}

	return c.JSON(fiber.Map{"message": "Short link deleted successfully"})
}

func invalidateLinkCache(ctx context.Context, linkID string) {
	if config.Redis == nil {
		return
	}

	var hash string
	var userID *string
	var routeID *string

	err := config.DB.QueryRow(
		ctx,
		`SELECT l.hash, l.user_id, u.route_id
		 FROM short_links l
		 LEFT JOIN users u ON l.user_id = u.id
		 WHERE l.id = $1`,
		linkID,
	).Scan(&hash, &userID, &routeID)

	if err != nil {
		log.Printf("Warning: Failed to retrieve link info for cache invalidation: %v", err)
		return
	}

	var cacheKey string
	if userID == nil {
		cacheKey = fmt.Sprintf("link:r:%s", hash)
	} else if routeID != nil {
		cacheKey = fmt.Sprintf("link:@%s:%s", *routeID, hash)
	} else {
		return
	}

	if err := config.Redis.Del(ctx, cacheKey).Err(); err != nil {
		log.Printf("Warning: Failed to invalidate cache key %s: %v", cacheKey, err)
	} else {
		log.Printf("Successfully invalidated cache key %s", cacheKey)
	}
}

func isValidURL(u string) bool {
	u = strings.TrimSpace(u)
	if u == "" {
		return false
	}
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")
}
