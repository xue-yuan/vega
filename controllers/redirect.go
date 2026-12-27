package controllers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"vega/clicklog"
	"vega/config"
	"vega/models"
	"vega/utils"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/sync/singleflight"
)

var redirectSfGroup singleflight.Group

const shortLinkColumns = `id, original_url, hash, user_id, password_hash, og_title, og_description, og_image, expires_at, is_one_time, is_active, fallback_url, is_ab_test, ios_url, android_url, desktop_url, is_geo_targeted, domain_id, folder_id, created_at`

func scanShortLink(row pgx.Row, l *models.ShortLink, passwordHash **string) error {
	return row.Scan(&l.ID, &l.OriginalURL, &l.Hash, &l.UserID, passwordHash, &l.OGTitle, &l.OGDescription,
		&l.OGImage, &l.ExpiresAt, &l.IsOneTime, &l.IsActive, &l.FallbackURL, &l.IsABTest, &l.IOSURL,
		&l.AndroidURL, &l.DesktopURL, &l.IsGeoTargeted, &l.DomainID, &l.FolderID, &l.CreatedAt)
}

func loadLinkRelations(ctx context.Context, l *models.ShortLink) {
	l.ABDestinations = []models.ABDestination{}
	l.GeoRules = []models.GeoRule{}

	if l.IsABTest {
		rows, err := config.DB.Query(ctx, "SELECT id, link_id, url, weight FROM link_destinations WHERE link_id = $1 ORDER BY id ASC", l.ID)
		if err != nil {
			log.Printf("Warning: Failed to load A/B destinations for link %d: %v", l.ID, err)
		} else {
			defer rows.Close()
			for rows.Next() {
				var dest models.ABDestination
				if err := rows.Scan(&dest.ID, &dest.LinkID, &dest.URL, &dest.Weight); err == nil {
					l.ABDestinations = append(l.ABDestinations, dest)
				}
			}
		}
	}

	if l.IsGeoTargeted {
		rows, err := config.DB.Query(ctx, "SELECT id, link_id, country_code, url FROM link_geo_rules WHERE link_id = $1 ORDER BY id ASC", l.ID)
		if err != nil {
			log.Printf("Warning: Failed to load geo rules for link %d: %v", l.ID, err)
		} else {
			defer rows.Close()
			for rows.Next() {
				var rule models.GeoRule
				if err := rows.Scan(&rule.ID, &rule.LinkID, &rule.CountryCode, &rule.URL); err == nil {
					l.GeoRules = append(l.GeoRules, rule)
				}
			}
		}
	}
}

func getShortLinkWithCache(ctx context.Context, cacheKey string, queryFunc func() (models.ShortLink, *string, error)) (models.ShortLink, error) {
	if config.Redis != nil {
		val, err := config.Redis.Get(ctx, cacheKey).Result()
		if err == nil {
			var link models.ShortLink
			if err := json.Unmarshal([]byte(val), &link); err != nil {
				log.Printf("Warning: Failed to unmarshal cache for %s: %v", cacheKey, err)
			} else {
				if link.ID == -1 {
					return models.ShortLink{}, pgx.ErrNoRows
				}
				return link, nil
			}
		}
	}

	resultVal, err, _ := redirectSfGroup.Do(cacheKey, func() (interface{}, error) {
		link, passwordHash, err := queryFunc()
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				if config.Redis != nil {
					sentinel := models.ShortLink{ID: -1}
					sentinelBytes, _ := json.Marshal(sentinel)
					_ = config.Redis.Set(ctx, cacheKey, string(sentinelBytes), 3*time.Minute).Err()
				}
				return nil, pgx.ErrNoRows
			}
			return nil, err
		}

		link.PasswordHash = passwordHash
		link.HasPassword = passwordHash != nil

		if config.Redis != nil {
			linkBytes, err := json.Marshal(link)
			if err == nil {
				randomMinutes := rand.Intn(60) + 1
				ttl := 24*time.Hour + time.Duration(randomMinutes)*time.Minute
				_ = config.Redis.Set(ctx, cacheKey, string(linkBytes), ttl).Err()
			}
		}

		return link, nil
	})

	if err != nil {
		return models.ShortLink{}, err
	}

	return resultVal.(models.ShortLink), nil
}

func RedirectNonMember(c fiber.Ctx) error {
	hash := c.Params("hash")
	if hash == "" {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Hash missing"})
	}
	if decoded, err := url.PathUnescape(hash); err == nil {
		hash = decoded
	}

	cacheKey := anonymousLinkCacheKey(hash)
	link, err := getShortLinkWithCache(context.Background(), cacheKey, func() (models.ShortLink, *string, error) {
		var l models.ShortLink
		var passwordHash *string
		err := scanShortLink(config.DB.QueryRow(
			context.Background(),
			`SELECT `+shortLinkColumns+`
			 FROM short_links
			 WHERE hash = $1 AND user_id IS NULL`,
			hash,
		), &l, &passwordHash)

		if err != nil {
			return l, nil, err
		}

		loadLinkRelations(context.Background(), &l)

		return l, passwordHash, nil
	})

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return renderNotFoundHTML(c)
		}
		return c.Status(fiber.StatusInternalServerError).SendString("Database error")
	}

	return executeRedirect(c, link)
}

func RedirectMember(c fiber.Ctx) error {
	routeIDParam := c.Params("route_id")
	hash := c.Params("hash")

	if !strings.HasPrefix(routeIDParam, "@") {
		return c.Next()
	}

	if decoded, err := url.PathUnescape(hash); err == nil {
		hash = decoded
	}

	cleanRouteID := strings.TrimPrefix(routeIDParam, "@")
	cacheKey := memberLinkCacheKey(cleanRouteID, hash)

	link, err := getShortLinkWithCache(context.Background(), cacheKey, func() (models.ShortLink, *string, error) {
		var l models.ShortLink
		var passwordHash *string
		err := scanShortLink(config.DB.QueryRow(
			context.Background(),
			`SELECT l.`+strings.ReplaceAll(shortLinkColumns, ", ", ", l.")+`
			 FROM short_links l
			 JOIN users u ON u.id = l.user_id
			 WHERE u.route_id = $1 AND l.hash = $2 AND l.domain_id IS NULL`,
			cleanRouteID, hash,
		), &l, &passwordHash)

		if err != nil {
			return l, nil, err
		}

		loadLinkRelations(context.Background(), &l)

		return l, passwordHash, nil
	})

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return renderNotFoundHTML(c)
		}
		return c.Status(fiber.StatusInternalServerError).SendString("Database error")
	}

	return executeRedirect(c, link)
}

// RedirectCustomDomain serves the single-segment shape a custom domain uses:
// https://go.acme.com/spring. It is registered last in the tree, so it only
// ever sees a path no other route claimed.
//
// Only a verified domain resolves. An unverified row is a claim, not proof of
// ownership, and serving it would let anyone answer for a hostname they merely
// typed into the form.
func RedirectCustomDomain(c fiber.Ctx) error {
	host := normalizeDomain(c.Hostname())
	hash := c.Params("hash")
	if host == "" || hash == "" {
		return c.Next()
	}
	if decoded, err := url.PathUnescape(hash); err == nil {
		hash = decoded
	}

	cacheKey := domainLinkCacheKey(host, hash)

	link, err := getShortLinkWithCache(context.Background(), cacheKey, func() (models.ShortLink, *string, error) {
		var l models.ShortLink
		var passwordHash *string
		err := scanShortLink(config.DB.QueryRow(
			context.Background(),
			`SELECT l.`+strings.ReplaceAll(shortLinkColumns, ", ", ", l.")+`
			 FROM short_links l
			 JOIN custom_domains d ON d.id = l.domain_id
			 WHERE lower(d.domain) = $1 AND d.verified_at IS NOT NULL AND l.hash = $2`,
			host, hash,
		), &l, &passwordHash)

		if err != nil {
			return l, nil, err
		}

		// Carried on the link so a write during the request (a one-time burn)
		// invalidates the key the link is actually served from.
		l.Domain = &host

		loadLinkRelations(context.Background(), &l)

		return l, passwordHash, nil
	})

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return renderNotFoundHTML(c)
		}
		return c.Status(fiber.StatusInternalServerError).SendString("Database error")
	}

	return executeRedirect(c, link)
}

func VerifyPassword(c fiber.Ctx) error {
	linkID, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid link ID"})
	}

	var req models.VerifyPasswordRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}

	var passwordHash string
	err = config.DB.QueryRow(
		context.Background(),
		"SELECT password_hash FROM short_links WHERE id = $1 AND password_hash IS NOT NULL",
		linkID,
	).Scan(&passwordHash)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Protected link not found"})
		}
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(req.Password)); err != nil {
		return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "Incorrect password"})
	}

	token, err := utils.SignPasswordToken(linkID, utils.PasswordAuthTTL)
	if err != nil {
		log.Printf("Failed to sign password auth token: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to issue access token"})
	}

	// The cookie is set by the API and read by the redirect server, which is a
	// cross-site context, so it needs SameSite=None — and browsers only accept
	// that with Secure. Over plain http (local development) a Secure cookie is
	// dropped outright, taking the whole password flow with it, so mirror the
	// deployment's scheme instead of hardcoding it.
	secure := crossSiteCookiesRequireSecure()
	sameSite := "None"
	if !secure {
		sameSite = "Lax"
	}

	c.Cookie(&fiber.Cookie{
		Name:     utils.PasswordAuthCookieName(linkID),
		Value:    token,
		Path:     "/",
		Expires:  time.Now().Add(utils.PasswordAuthTTL),
		HTTPOnly: true,
		Secure:   secure,
		SameSite: sameSite,
	})

	return c.JSON(fiber.Map{"message": "Verification successful"})
}

func executeRedirect(c fiber.Ctx, link models.ShortLink) error {
	frontendURL := os.Getenv("FRONTEND_URL")
	if frontendURL == "" {
		frontendURL = "http://localhost:5173"
	}

	if !link.IsActive {
		return renderBurnedResponse(c, link)
	}

	if link.ExpiresAt != nil && time.Now().After(*link.ExpiresAt) {
		if link.FallbackURL != nil && *link.FallbackURL != "" {
			return c.Redirect().Status(fiber.StatusFound).To(*link.FallbackURL)
		}
		return renderNotice(c, expiredPage)
	}

	if link.HasPassword {
		if !utils.VerifyPasswordToken(link.ID, c.Cookies(utils.PasswordAuthCookieName(link.ID))) {
			originalPath := c.OriginalURL()
			passwordPromptURL := fmt.Sprintf("%s/verify-password/%d?redirect=%s", frontendURL, link.ID, url.QueryEscape(originalPath))

			if hasOGTags(link) {
				return renderOGRedirectHTML(c, link, passwordPromptURL)
			}

			return c.Redirect().To(passwordPromptURL)
		}
	}

	// A crawler unfurling the link or a browser prefetching it has not consumed
	// the one-time use, so it must neither burn the link nor count as a click.
	automated := isAutomatedVisit(c)

	if link.IsOneTime && !automated {
		burned := false
		tag, err := config.DB.Exec(context.Background(), "UPDATE short_links SET is_active = false WHERE id = $1 AND is_active = true", link.ID)
		if err != nil {
			log.Printf("Error updating one-time link is_active status: %v", err)
		} else {
			burned = tag.RowsAffected() == 1
		}

		invalidateLinkCacheByHash(context.Background(), link.UserID, link.Domain, link.Hash)

		if err == nil && !burned {
			link.IsActive = false
			return renderBurnedResponse(c, link)
		}
	}

	// Resolved before logging so the click record can carry the destination that
	// was actually served — without it an A/B test has no way to report a winner.
	target := determineRedirectTarget(c, link)

	if !automated {
		logClick(c, link.ID, target)
	}

	if hasOGTags(link) {
		return renderOGRedirectHTML(c, link, target.URL)
	}

	return c.Redirect().Status(fiber.StatusFound).To(target.URL)
}

// Why a particular destination was served. Recorded with every click so the
// dashboard can separate "this variant won" from "this country was routed away".
const (
	ruleDefault = "default"
	ruleDevice  = "device"
	ruleGeo     = "geo"
	ruleAB      = "ab"
)

// redirectTarget is the resolved destination together with the request
// attributes that selected it. Carrying them out of the resolver means the
// click log can attribute a visit to an A/B variant or a geo rule rather than
// recording only that the link was clicked.
type redirectTarget struct {
	URL     string
	Rule    string
	Device  string
	Country string
}

func determineRedirectTarget(c fiber.Ctx, link models.ShortLink) redirectTarget {
	target := redirectTarget{
		URL:     link.OriginalURL,
		Rule:    ruleDefault,
		Device:  getDeviceType(c.Get("User-Agent")),
		Country: resolveCountry(c),
	}

	switch {
	case target.Device == "ios" && link.IOSURL != nil && *link.IOSURL != "":
		target.URL, target.Rule = *link.IOSURL, ruleDevice
		return target
	case target.Device == "android" && link.AndroidURL != nil && *link.AndroidURL != "":
		target.URL, target.Rule = *link.AndroidURL, ruleDevice
		return target
	case target.Device == "desktop" && link.DesktopURL != nil && *link.DesktopURL != "":
		target.URL, target.Rule = *link.DesktopURL, ruleDevice
		return target
	}

	if link.IsGeoTargeted && len(link.GeoRules) > 0 && target.Country != "" {
		for _, rule := range link.GeoRules {
			if strings.ToUpper(rule.CountryCode) == target.Country {
				target.URL, target.Rule = rule.URL, ruleGeo
				return target
			}
		}
	}

	if link.IsABTest && len(link.ABDestinations) > 0 {
		target.URL, target.Rule = pickWeightedDestination(link.ABDestinations), ruleAB
		return target
	}

	return target
}

func pickWeightedDestination(destinations []models.ABDestination) string {
	totalWeight := 0
	for _, dest := range destinations {
		totalWeight += dest.Weight
	}

	if totalWeight > 0 {
		r := rand.Intn(totalWeight)
		current := 0
		for _, dest := range destinations {
			current += dest.Weight
			if r < current {
				return dest.URL
			}
		}
	}

	return destinations[0].URL
}

// resolveCountry returns an ISO 3166-1 alpha-2 code, or "" when the origin is
// unknown. Client-supplied hints are only honoured when ALLOW_GEO_OVERRIDE is
// on, so production can't be spoofed with a query string.
func resolveCountry(c fiber.Ctx) string {
	country := ""
	if geoOverrideEnabled() {
		country = c.Query("country")
		if country == "" {
			country = c.Get("X-Mock-Country")
		}
	}
	if country == "" {
		country = c.Get(countryHeader())
	}

	country = strings.ToUpper(strings.TrimSpace(country))

	// Cloudflare sends XX for anonymised clients and T1 for Tor exits; neither
	// is a country and neither should match a geo rule.
	if country == "XX" || country == "T1" {
		return ""
	}

	return country
}

func renderBurnedResponse(c fiber.Ctx, link models.ShortLink) error {
	if link.FallbackURL != nil && *link.FallbackURL != "" {
		return c.Redirect().Status(fiber.StatusFound).To(*link.FallbackURL)
	}

	return renderNotice(c, burnedPage)
}

// crossSiteCookiesRequireSecure reports whether the deployment is served over
// https, which is the only case where a SameSite=None cookie is accepted.
func crossSiteCookiesRequireSecure() bool {
	frontend := os.Getenv("FRONTEND_URL")
	if frontend == "" {
		return false
	}
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(frontend)), "https://")
}

func geoOverrideEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("ALLOW_GEO_OVERRIDE")), "true")
}

const defaultCountryHeader = "CF-IPCountry"

// countryHeader names the request header the edge in front of this server uses
// to report the visitor's country. Cloudflare sends CF-IPCountry; other hosts
// use their own (Vercel: X-Vercel-IP-Country), so it is configuration rather
// than code. Only trust a header your edge overwrites on every request — a
// header it merely passes through is client-controlled.
func countryHeader() string {
	if header := strings.TrimSpace(os.Getenv("COUNTRY_HEADER")); header != "" {
		return header
	}
	return defaultCountryHeader
}

func getDeviceType(ua string) string {
	ua = strings.ToLower(ua)
	if strings.Contains(ua, "iphone") || strings.Contains(ua, "ipad") || strings.Contains(ua, "ipod") {
		return "ios"
	}
	if strings.Contains(ua, "android") {
		return "android"
	}
	return "desktop"
}

func hasOGTags(link models.ShortLink) bool {
	return (link.OGTitle != nil && *link.OGTitle != "") ||
		(link.OGDescription != nil && *link.OGDescription != "") ||
		(link.OGImage != nil && *link.OGImage != "")
}

func renderOGRedirectHTML(c fiber.Ctx, link models.ShortLink, targetURL string) error {
	return renderInterstitial(c, link, targetURL)
}

func renderNotFoundHTML(c fiber.Ctx) error {
	return renderNotice(c, notFoundPage)
}

func logClick(c fiber.Ctx, linkID int, target redirectTarget) {
	browser, osName := utils.ParseUserAgent(c.Get("User-Agent"))

	referrer := c.Get("Referer")
	if referrer == "" {
		referrer = "Direct"
	} else if u, err := url.Parse(referrer); err == nil && u.Host != "" {
		referrer = u.Host
	}

	country := target.Country
	if country == "" {
		country = "Unknown"
	}

	clicklog.Record(clicklog.Event{
		LinkID:      int32(linkID),
		ClickedAt:   time.Now().UTC(),
		Browser:     browser,
		OS:          osName,
		Referrer:    referrer,
		Destination: target.URL,
		Rule:        target.Rule,
		Device:      target.Device,
		Country:     country,
	})
}
