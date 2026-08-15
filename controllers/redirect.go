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

	"vega-backend/clicklog"
	"vega-backend/config"
	"vega-backend/models"
	"vega-backend/utils"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/sync/singleflight"
)

var redirectSfGroup singleflight.Group

const shortLinkColumns = `id, original_url, hash, user_id, password_hash, og_title, og_description, og_image, expires_at, is_one_time, is_active, fallback_url, is_ab_test, ios_url, android_url, desktop_url, is_geo_targeted, created_at`

func scanShortLink(row pgx.Row, l *models.ShortLink, passwordHash **string) error {
	return row.Scan(&l.ID, &l.OriginalURL, &l.Hash, &l.UserID, passwordHash, &l.OGTitle, &l.OGDescription,
		&l.OGImage, &l.ExpiresAt, &l.IsOneTime, &l.IsActive, &l.FallbackURL, &l.IsABTest, &l.IOSURL,
		&l.AndroidURL, &l.DesktopURL, &l.IsGeoTargeted, &l.CreatedAt)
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
			 WHERE u.route_id = $1 AND l.hash = $2`,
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

	c.Cookie(&fiber.Cookie{
		Name:     utils.PasswordAuthCookieName(linkID),
		Value:    token,
		Path:     "/",
		Expires:  time.Now().Add(utils.PasswordAuthTTL),
		HTTPOnly: true,
		Secure:   true,
		SameSite: "None",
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
		c.Set("Content-Type", "text/html; charset=utf-8")
		return c.Status(fiber.StatusGone).SendString(`<!DOCTYPE html>
<html>
<head>
  <meta charset="utf-8">
  <title>Link Expired - Vega</title>
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <script src="https://cdn.tailwindcss.com"></script>
</head>
<body class="bg-zinc-950 text-zinc-100 min-h-screen flex items-center justify-center p-6 font-sans">
  <div class="max-w-md w-full text-center space-y-4 border border-zinc-800/80 bg-zinc-900/40 backdrop-blur-xl p-8 rounded-3xl shadow-2xl">
    <div class="mx-auto text-rose-400 bg-rose-950/20 w-fit p-4 rounded-full border border-rose-500/20">
      <svg xmlns="http://www.w3.org/2000/svg" fill="none" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" class="w-8 h-8">
        <path stroke-linecap="round" stroke-linejoin="round" d="M12 9v2m0 4h.01m-6.938 4h13.856c1.54 0 2.502-1.667 1.732-3L13.732 4c-.77-1.333-2.694-1.333-3.464 0L3.34 16c-.77 1.333.192 3 1.732 3z" />
      </svg>
    </div>
    <h1 class="text-2xl font-bold tracking-tight">This Link Has Expired</h1>
    <p class="text-zinc-400 text-sm">The creator set an expiration limit on this URL, and it is no longer available.</p>
  </div>
</body>
</html>`)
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

	if link.IsOneTime {
		burned := false
		tag, err := config.DB.Exec(context.Background(), "UPDATE short_links SET is_active = false WHERE id = $1 AND is_active = true", link.ID)
		if err != nil {
			log.Printf("Error updating one-time link is_active status: %v", err)
		} else {
			burned = tag.RowsAffected() == 1
		}

		invalidateLinkCacheByHash(context.Background(), link.UserID, link.Hash)

		if err == nil && !burned {
			link.IsActive = false
			return renderBurnedResponse(c, link)
		}
	}

	logClickAsync(c, link.ID)

	targetURL := determineRedirectTarget(c, link)

	if hasOGTags(link) {
		return renderOGRedirectHTML(c, link, targetURL)
	}

	return c.Redirect().Status(fiber.StatusFound).To(targetURL)
}

func determineRedirectTarget(c fiber.Ctx, link models.ShortLink) string {
	ua := c.Get("User-Agent")
	device := getDeviceType(ua)
	if device == "ios" && link.IOSURL != nil && *link.IOSURL != "" {
		return *link.IOSURL
	}
	if device == "android" && link.AndroidURL != nil && *link.AndroidURL != "" {
		return *link.AndroidURL
	}
	if device == "desktop" && link.DesktopURL != nil && *link.DesktopURL != "" {
		return *link.DesktopURL
	}

	if link.IsGeoTargeted && len(link.GeoRules) > 0 {
		country := ""
		if geoOverrideEnabled() {
			country = c.Query("country")
			if country == "" {
				country = c.Get("X-Mock-Country")
			}
		}
		if country == "" {
			country = c.Get("CF-IPCountry")
		}
		country = strings.ToUpper(strings.TrimSpace(country))
		if country != "" {
			for _, rule := range link.GeoRules {
				if strings.ToUpper(rule.CountryCode) == country {
					return rule.URL
				}
			}
		}
	}

	if link.IsABTest && len(link.ABDestinations) > 0 {
		totalWeight := 0
		for _, dest := range link.ABDestinations {
			totalWeight += dest.Weight
		}
		if totalWeight > 0 {
			r := rand.Intn(totalWeight)
			current := 0
			for _, dest := range link.ABDestinations {
				current += dest.Weight
				if r < current {
					return dest.URL
				}
			}
		}
		return link.ABDestinations[0].URL
	}

	return link.OriginalURL
}

func renderBurnedResponse(c fiber.Ctx, link models.ShortLink) error {
	if link.FallbackURL != nil && *link.FallbackURL != "" {
		return c.Redirect().Status(fiber.StatusFound).To(*link.FallbackURL)
	}

	c.Set("Content-Type", "text/html; charset=utf-8")
	return c.Status(fiber.StatusGone).SendString(`<!DOCTYPE html>
<html>
<head>
  <meta charset="utf-8">
  <title>Link Burned - Vega</title>
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <script src="https://cdn.tailwindcss.com"></script>
</head>
<body class="bg-zinc-950 text-zinc-100 min-h-screen flex items-center justify-center p-6 font-sans">
  <div class="max-w-md w-full text-center space-y-4 border border-zinc-800/80 bg-zinc-900/40 backdrop-blur-xl p-8 rounded-3xl shadow-2xl">
    <div class="mx-auto text-amber-500 bg-amber-950/20 w-fit p-4 rounded-full border border-amber-500/20">
      <svg xmlns="http://www.w3.org/2000/svg" fill="none" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" class="w-8 h-8">
        <path stroke-linecap="round" stroke-linejoin="round" d="M12 9v2m0 4h.01m-6.938 4h13.856c1.54 0 2.502-1.667 1.732-3L13.732 4c-.77-1.333-2.694-1.333-3.464 0L3.34 16c-.77 1.333.192 3 1.732 3z" />
      </svg>
    </div>
    <h1 class="text-2xl font-bold tracking-tight">This Link Has Been Burned</h1>
    <p class="text-zinc-400 text-sm">This was a one-time use link, and it has already been accessed and burned.</p>
  </div>
</body>
</html>`)
}

func geoOverrideEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("ALLOW_GEO_OVERRIDE")), "true")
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
	title := ""
	if link.OGTitle != nil {
		title = *link.OGTitle
	}
	desc := ""
	if link.OGDescription != nil {
		desc = *link.OGDescription
	}
	img := ""
	if link.OGImage != nil {
		img = *link.OGImage
	}

	requestURL := c.BaseURL() + c.OriginalURL()

	jsTargetURLBytes, err := json.Marshal(targetURL)
	jsTargetURL := ""
	if err != nil {
		jsTargetURL = fmt.Sprintf("%q", targetURL)
	} else {
		jsTargetURL = string(jsTargetURLBytes)
	}

	htmlTargetURL := escapeHTML(targetURL)

	c.Set("Content-Type", "text/html; charset=utf-8")
	html := fmt.Sprintf(`<!DOCTYPE html>
<html>
<head>
  <meta charset="utf-8">
  <title>%s</title>

  <!-- Open Graph / Facebook -->
  <meta property="og:type" content="website" />
  <meta property="og:url" content="%s" />
  <meta property="og:title" content="%s" />
  <meta property="og:description" content="%s" />
  <meta property="og:image" content="%s" />
  <meta property="og:site_name" content="Vega" />

  <!-- Twitter Card -->
  <meta name="twitter:card" content="summary_large_image" />
  <meta name="twitter:url" content="%s" />
  <meta name="twitter:title" content="%s" />
  <meta name="twitter:description" content="%s" />
  <meta name="twitter:image" content="%s" />

  <!-- Immediate Redirect -->
  <meta http-equiv="refresh" content="0;url=%s" />
  <script>window.location.replace(%s);</script>
</head>
<body>
  <p>Redirecting to <a href="%s">%s</a>...</p>
</body>
</html>`,
		escapeHTML(title),
		escapeHTML(requestURL),
		escapeHTML(title),
		escapeHTML(desc),
		escapeHTML(img),
		escapeHTML(requestURL),
		escapeHTML(title),
		escapeHTML(desc),
		escapeHTML(img),
		htmlTargetURL,
		jsTargetURL,
		htmlTargetURL,
		htmlTargetURL,
	)
	return c.SendString(html)
}

func escapeHTML(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, "\"", "&quot;")
	s = strings.ReplaceAll(s, "'", "&#39;")
	return s
}

func renderNotFoundHTML(c fiber.Ctx) error {
	c.Set("Content-Type", "text/html; charset=utf-8")
	return c.Status(fiber.StatusNotFound).SendString(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>Link Not Found - Vega</title>
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <script src="https://cdn.tailwindcss.com"></script>
</head>
<body class="bg-zinc-950 text-zinc-100 min-h-screen flex items-center justify-center p-6 font-sans">
  <div class="max-w-md w-full text-center space-y-6">
    <p class="text-8xl font-black text-zinc-800 select-none">404</p>
    <div class="space-y-4 border border-zinc-800/80 bg-zinc-900/40 backdrop-blur-xl p-8 rounded-3xl shadow-2xl">
      <div class="mx-auto text-rose-400 bg-rose-950/20 w-fit p-4 rounded-full border border-rose-500/20">
        <svg xmlns="http://www.w3.org/2000/svg" fill="none" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor" class="w-8 h-8">
          <path stroke-linecap="round" stroke-linejoin="round" d="M13.19 8.688a4.5 4.5 0 0 1 1.242 7.244l-4.5 4.5a4.5 4.5 0 0 1-6.364-6.364l1.757-1.757m13.35-.622 1.757-1.757a4.5 4.5 0 0 0-6.364-6.364l-4.5 4.5a4.5 4.5 0 0 0 1.242 7.244" />
        </svg>
      </div>
      <h1 class="text-2xl font-bold tracking-tight">Short Link Not Found</h1>
      <p class="text-zinc-400 text-sm">This link doesn&apos;t exist or may have been removed. Double-check the URL and try again.</p>
    </div>
  </div>
</body>
</html>`)
}

func logClickAsync(c fiber.Ctx, linkID int) {
	purpose := strings.ToLower(c.Get("Purpose"))
	secPurpose := strings.ToLower(c.Get("Sec-Purpose"))
	xPurpose := strings.ToLower(c.Get("X-Purpose"))
	secPrerender := strings.ToLower(c.Get("Sec-Prerender"))
	xMoz := strings.ToLower(c.Get("X-Moz"))

	if strings.Contains(purpose, "prefetch") || strings.Contains(purpose, "prerender") ||
		strings.Contains(secPurpose, "prefetch") || strings.Contains(secPurpose, "prerender") ||
		strings.Contains(xPurpose, "prefetch") || strings.Contains(xPurpose, "prerender") ||
		strings.Contains(secPrerender, "prefetch") || strings.Contains(secPrerender, "prerender") ||
		strings.Contains(xMoz, "prefetch") {
		return
	}

	browser, osName := utils.ParseUserAgent(c.Get("User-Agent"))

	referrer := c.Get("Referer")
	if referrer == "" {
		referrer = "Direct"
	} else if u, err := url.Parse(referrer); err == nil && u.Host != "" {
		referrer = u.Host
	}

	clicklog.Record(clicklog.Event{
		LinkID:    int32(linkID),
		ClickedAt: time.Now().UTC(),
		Browser:   browser,
		OS:        osName,
		Referrer:  referrer,
	})
}
