package controllers

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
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
)

const (
	// Length of an auto-generated hash. 7 base62-ish characters is ~3.5e12
	// values, so collisions are rare enough that a handful of retries is plenty.
	generatedHashLength = 7

	hashGenerationAttempts = 5
)

// customHashRegex is a whitelist rather than a blocklist. The previous approach
// stripped "/", "?" and "#" and accepted whatever was left, which let through
// spaces, percent-escapes (unreachable once the redirect handler unescapes the
// path) and strings longer than the column.
var customHashRegex = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func CreateShortLink(c fiber.Ctx) error {
	var req models.CreateLinkRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}

	req.OriginalURL = strings.TrimSpace(req.OriginalURL)
	if req.OriginalURL == "" {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Destination URL is required"})
	}

	if req.IsABTest {
		for i := range req.ABDestinations {
			dest := &req.ABDestinations[i]
			dest.URL = strings.TrimSpace(dest.URL)
			if dest.URL != "" && dest.Weight <= 0 {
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
			if len(rule.CountryCode) != 2 {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Geo rule country code must be exactly 2 characters (ISO 3166-1 alpha-2)"})
			}
		}
	}

	if err := validateDestinations(context.Background(), createDestinationFields(req)...); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}

	var userID *string
	if val := c.Locals("user_id"); val != nil {
		uid := val.(string)
		userID = &uid
	}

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

	customHash := ""
	if userID != nil && req.CustomHash != nil && strings.TrimSpace(*req.CustomHash) != "" {
		customHash = strings.TrimSpace(*req.CustomHash)
		if !customHashRegex.MatchString(customHash) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"error": "Custom hash may only contain letters, numbers, hyphens and underscores, up to 64 characters",
			})
		}
	}

	var ogTitle, ogDescription, ogImage *string
	var expiresAt *time.Time
	var isOneTime bool
	var fallbackURL *string
	var isABTest bool
	var iosURL, androidURL, desktopURL *string
	var isGeoTargeted bool
	var domainID, folderID *int
	var tagIDs []int
	var domainHost *string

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

		// Every organisational reference is re-checked against the caller.
		// These IDs arrive from the client and are otherwise unauthenticated.
		if req.DomainID != nil {
			host, err := verifiedDomainForUser(context.Background(), *userID, *req.DomainID)
			if err != nil {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Domain not found or not verified yet"})
			}
			domainID = req.DomainID
			domainHost = &host
		}

		if req.FolderID != nil {
			if err := ownedFolderID(context.Background(), *userID, *req.FolderID); err != nil {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			}
			folderID = req.FolderID
		}

		owned, err := ownedTagIDs(context.Background(), *userID, req.TagIDs)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		tagIDs = owned
	}

	tx, err := config.DB.Begin(context.Background())
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Transaction start error"})
	}
	defer tx.Rollback(context.Background())

	insert := func(hash string) (models.ShortLink, error) {
		var link models.ShortLink
		err := tx.QueryRow(
			context.Background(),
			`INSERT INTO short_links (original_url, hash, user_id, password_hash, og_title, og_description, og_image, expires_at, is_one_time, fallback_url, is_ab_test, ios_url, android_url, desktop_url, is_geo_targeted, domain_id, folder_id)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
			 ON CONFLICT DO NOTHING
			 RETURNING id, original_url, hash, user_id, password_hash IS NOT NULL, og_title, og_description, og_image, expires_at, is_one_time, is_active, fallback_url, is_ab_test, ios_url, android_url, desktop_url, is_geo_targeted, domain_id, folder_id, created_at`,
			req.OriginalURL, hash, userID, passwordHash, ogTitle, ogDescription, ogImage, expiresAt, isOneTime, fallbackURL, isABTest, iosURL, androidURL, desktopURL, isGeoTargeted, domainID, folderID,
		).Scan(&link.ID, &link.OriginalURL, &link.Hash, &link.UserID, &link.HasPassword, &link.OGTitle, &link.OGDescription, &link.OGImage, &link.ExpiresAt, &link.IsOneTime, &link.IsActive, &link.FallbackURL, &link.IsABTest, &link.IOSURL, &link.AndroidURL, &link.DesktopURL, &link.IsGeoTargeted, &link.DomainID, &link.FolderID, &link.CreatedAt)
		return link, err
	}

	var link models.ShortLink
	var hash string

	if customHash != "" {
		// ON CONFLICT DO NOTHING returns no row when the partial unique index
		// rejects the hash, which is the only way it can fail here.
		link, err = insert(customHash)
		if errors.Is(err, pgx.ErrNoRows) {
			message := "You have already used this custom hash"
			if domainHost != nil {
				message = "That path is already taken on " + *domainHost
			}
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": message})
		}
		if err != nil {
			log.Printf("Failed to insert short link: %v", err)
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to create short link"})
		}
		hash = customHash
	} else {
		// Letting the unique index arbitrate means one round-trip per attempt
		// instead of a SELECT-then-INSERT that races anyway. A conflict inside
		// ON CONFLICT DO NOTHING does not abort the transaction, so retries can
		// reuse it.
		for attempt := range hashGenerationAttempts {
			candidate, genErr := utils.GenerateRandomHash(generatedHashLength)
			if genErr != nil {
				log.Printf("Failed to generate link hash: %v", genErr)
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to generate link hash"})
			}

			link, err = insert(candidate)
			if err == nil {
				hash = candidate
				break
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				log.Printf("Failed to insert short link: %v", err)
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to create short link"})
			}

			log.Printf("Hash collision on attempt %d/%d, retrying", attempt+1, hashGenerationAttempts)
		}

		if hash == "" {
			log.Printf("Gave up generating a unique hash after %d attempts", hashGenerationAttempts)
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to generate a unique link hash"})
		}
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

	if len(tagIDs) > 0 {
		if err := replaceLinkTags(context.Background(), tx, link.ID, tagIDs); err != nil {
			log.Printf("Failed to attach tags to link %d: %v", link.ID, err)
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save tags"})
		}
	}

	err = tx.Commit(context.Background())
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to commit short link"})
	}

	link.Domain = domainHost
	invalidateLinkCacheByHash(context.Background(), userID, domainHost, hash)

	if len(tagIDs) > 0 {
		loadLinkTags(context.Background(), []*models.ShortLink{&link})
	}

	return c.Status(fiber.StatusCreated).JSON(link)
}

const (
	defaultLinksPerPage = 20
	maxLinksPerPage     = 100
)

// Columns the list may be ordered by. A whitelist because the value is
// interpolated into SQL — it can never come straight from the query string.
var linkSortColumns = map[string]string{
	"created_at": "created_at",
	"hash":       "hash",
	"expires_at": "expires_at",
}

// linkFilters is the parsed, validated form of the list query string.
type linkFilters struct {
	search string
	sort   string
	order  string
	status string

	// Organisational filters. A nil ID means "not filtering by this". The
	// unfiled/noDomain flags are separate booleans because "has no folder" is a
	// real selection that the ID space cannot express.
	tagID    *int
	folderID *int
	unfiled  bool
	domainID *int
	noDomain bool
}

// parseOwnedID reads a filter that accepts either a row ID or the literal
// "none". It returns the ID, whether "none" was asked for, and an error for
// anything else.
func parseOwnedID(raw, name string) (*int, bool, error) {
	raw = strings.TrimSpace(raw)
	switch raw {
	case "", "all":
		return nil, false, nil
	case "none":
		return nil, true, nil
	}

	id, err := strconv.Atoi(raw)
	if err != nil || id <= 0 {
		return nil, false, fmt.Errorf("%s must be a numeric id or \"none\"", name)
	}

	return &id, false, nil
}

func parseLinkFilters(c fiber.Ctx) (linkFilters, error) {
	f := linkFilters{
		search: strings.TrimSpace(fiber.Query(c, "q", "")),
		sort:   fiber.Query(c, "sort", "created_at"),
		order:  strings.ToLower(fiber.Query(c, "order", "desc")),
		status: fiber.Query(c, "status", "all"),
	}

	if _, ok := linkSortColumns[f.sort]; !ok {
		return f, fmt.Errorf("sort must be one of created_at, hash or expires_at")
	}
	if f.order != "asc" && f.order != "desc" {
		return f, fmt.Errorf("order must be asc or desc")
	}
	switch f.status {
	case "all", "active", "paused", "expired":
	default:
		return f, fmt.Errorf("status must be one of all, active, paused or expired")
	}

	if len(f.search) > 200 {
		return f, fmt.Errorf("search query is too long")
	}

	tagID, tagNone, err := parseOwnedID(fiber.Query(c, "tag", ""), "tag")
	if err != nil {
		return f, err
	}
	if tagNone {
		return f, fmt.Errorf("tag must be a numeric id")
	}
	f.tagID = tagID

	if f.folderID, f.unfiled, err = parseOwnedID(fiber.Query(c, "folder", ""), "folder"); err != nil {
		return f, err
	}
	if f.domainID, f.noDomain, err = parseOwnedID(fiber.Query(c, "domain", ""), "domain"); err != nil {
		return f, err
	}

	return f, nil
}

// where builds the filter clause shared by the count and the page query,
// starting placeholders after the caller's existing args.
func (f linkFilters) where(args []any) (string, []any) {
	clauses := []string{fmt.Sprintf("user_id = $%d", len(args))}

	if f.search != "" {
		// ILIKE over hash and destination. The leading wildcard rules out an
		// index, which is fine at per-user scale: the user_id predicate has
		// already cut the scan down to one account's links.
		args = append(args, "%"+f.search+"%")
		clauses = append(clauses, fmt.Sprintf("(hash ILIKE $%d OR original_url ILIKE $%d)", len(args), len(args)))
	}

	switch f.status {
	case "active":
		clauses = append(clauses, "is_active = true AND (expires_at IS NULL OR expires_at > now())")
	case "paused":
		clauses = append(clauses, "is_active = false")
	case "expired":
		clauses = append(clauses, "expires_at IS NOT NULL AND expires_at <= now()")
	}

	// EXISTS rather than a join, so a link carrying several tags still appears
	// once and the LIMIT keeps counting rows rather than tag pairs.
	if f.tagID != nil {
		args = append(args, *f.tagID)
		clauses = append(clauses, fmt.Sprintf(
			"EXISTS (SELECT 1 FROM link_tags lt WHERE lt.link_id = short_links.id AND lt.tag_id = $%d)", len(args),
		))
	}

	switch {
	case f.unfiled:
		clauses = append(clauses, "folder_id IS NULL")
	case f.folderID != nil:
		args = append(args, *f.folderID)
		clauses = append(clauses, fmt.Sprintf("folder_id = $%d", len(args)))
	}

	switch {
	case f.noDomain:
		clauses = append(clauses, "domain_id IS NULL")
	case f.domainID != nil:
		args = append(args, *f.domainID)
		clauses = append(clauses, fmt.Sprintf("domain_id = $%d", len(args)))
	}

	return strings.Join(clauses, " AND "), args
}

func (f linkFilters) orderBy() string {
	// Both halves are whitelisted above; id is the tiebreaker so pagination is
	// stable when the sort column has duplicates.
	return fmt.Sprintf("ORDER BY %s %s NULLS LAST, id %s", linkSortColumns[f.sort], f.order, f.order)
}

func GetUserShortLinks(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	filters, err := parseLinkFilters(c)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}

	page := fiber.Query(c, "page", 1)
	if page < 1 {
		page = 1
	}
	limit := fiber.Query(c, "limit", defaultLinksPerPage)
	if limit < 1 {
		limit = defaultLinksPerPage
	}
	limit = min(limit, maxLinksPerPage)

	where, args := filters.where([]any{userID})

	var total int
	if err := config.DB.QueryRow(
		context.Background(),
		"SELECT count(*) FROM short_links WHERE "+where,
		args...,
	).Scan(&total); err != nil {
		log.Printf("Failed to count user short links: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	pageArgs := append(append([]any{}, args...), limit, (page-1)*limit)
	rows, err := config.DB.Query(
		context.Background(),
		fmt.Sprintf(
			`SELECT %s
			 FROM short_links
			 WHERE %s
			 %s
			 LIMIT $%d OFFSET $%d`,
			shortLinkColumns, where, filters.orderBy(), len(pageArgs)-1, len(pageArgs),
		),
		pageArgs...,
	)
	if err != nil {
		log.Printf("Failed to query user short links: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}
	defer rows.Close()

	links := []models.ShortLink{}
	for rows.Next() {
		var link models.ShortLink
		var passwordHash *string
		if err := scanShortLink(rows, &link, &passwordHash); err != nil {
			log.Printf("Row scan error: %v", err)
			continue
		}
		link.HasPassword = passwordHash != nil
		links = append(links, link)
	}

	hydrateLinkPage(context.Background(), links)

	return c.JSON(models.PaginatedLinksResponse{
		Links: links,
		Total: total,
		Page:  page,
		Limit: limit,
	})
}

// hydrateLinkPage fills in everything that does not live on the short_links row
// itself. Each relation costs one query for the whole page rather than one per
// link, which is what keeps the dashboard list to a fixed number of round-trips.
func hydrateLinkPage(ctx context.Context, links []models.ShortLink) {
	if len(links) == 0 {
		return
	}

	linkIDs := make([]int, len(links))
	byID := make(map[int]*models.ShortLink, len(links))
	pointers := make([]*models.ShortLink, len(links))

	for i := range links {
		linkIDs[i] = links[i].ID
		links[i].ABDestinations = []models.ABDestination{}
		links[i].GeoRules = []models.GeoRule{}
		byID[links[i].ID] = &links[i]
		pointers[i] = &links[i]
	}

	destRows, err := config.DB.Query(
		ctx,
		`SELECT id, link_id, url, weight FROM link_destinations WHERE link_id = ANY($1) ORDER BY id ASC`,
		linkIDs,
	)
	if err == nil {
		for destRows.Next() {
			var dest models.ABDestination
			if err := destRows.Scan(&dest.ID, &dest.LinkID, &dest.URL, &dest.Weight); err == nil {
				if l, ok := byID[dest.LinkID]; ok {
					l.ABDestinations = append(l.ABDestinations, dest)
				}
			}
		}
		destRows.Close()
	}

	geoRows, err := config.DB.Query(
		ctx,
		`SELECT id, link_id, country_code, url FROM link_geo_rules WHERE link_id = ANY($1) ORDER BY id ASC`,
		linkIDs,
	)
	if err == nil {
		for geoRows.Next() {
			var rule models.GeoRule
			if err := geoRows.Scan(&rule.ID, &rule.LinkID, &rule.CountryCode, &rule.URL); err == nil {
				if l, ok := byID[rule.LinkID]; ok {
					l.GeoRules = append(l.GeoRules, rule)
				}
			}
		}
		geoRows.Close()
	}

	loadLinkTags(ctx, pointers)
	loadLinkDomains(ctx, pointers)
}

func UpdateShortLink(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)
	linkID := c.Params("id")

	var req models.UpdateLinkRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}

	// Unlike the optional destinations, original_url is the fallback the whole
	// link depends on, so clearing it is not allowed — only replacing it.
	if req.OriginalURL != nil {
		*req.OriginalURL = strings.TrimSpace(*req.OriginalURL)
		if *req.OriginalURL == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Destination URL is required"})
		}
	}

	for i := range req.ABDestinations {
		dest := &req.ABDestinations[i]
		dest.URL = strings.TrimSpace(dest.URL)
		if dest.URL != "" && dest.Weight <= 0 {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "A/B testing destination weight must be greater than 0"})
		}
	}

	for i := range req.GeoRules {
		rule := &req.GeoRules[i]
		rule.URL = strings.TrimSpace(rule.URL)
		rule.CountryCode = strings.TrimSpace(rule.CountryCode)
		if rule.URL == "" || rule.CountryCode == "" {
			continue
		}
		if len(rule.CountryCode) != 2 {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Geo rule country code must be exactly 2 characters (ISO 3166-1 alpha-2)"})
		}
	}

	if err := validateDestinations(context.Background(), updateDestinationFields(req)...); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
	}

	var dbUserID, routeID, domainHost *string
	var hash string
	err := config.DB.QueryRow(
		context.Background(),
		`SELECT `+linkCacheIdentity+`
		 `+linkCacheIdentityFrom+`
		 WHERE l.id = $1`,
		linkID,
	).Scan(&dbUserID, &routeID, &domainHost, &hash)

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

	if req.OriginalURL != nil {
		update.set("original_url", *req.OriginalURL)
	}
	if req.IsActive != nil {
		update.set("is_active", *req.IsActive)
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

	// Moving a link between namespaces changes the key it is cached under, so
	// the destination host is tracked alongside the one it is leaving.
	newDomainHost := domainHost
	switch {
	case req.ClearDomain:
		update.set("domain_id", nil)
		newDomainHost = nil
	case req.DomainID != nil:
		host, err := verifiedDomainForUser(context.Background(), userID, *req.DomainID)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Domain not found or not verified yet"})
		}
		update.set("domain_id", *req.DomainID)
		newDomainHost = &host
	}

	switch {
	case req.ClearFolder:
		update.set("folder_id", nil)
	case req.FolderID != nil:
		if err := ownedFolderID(context.Background(), userID, *req.FolderID); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		update.set("folder_id", *req.FolderID)
	}

	// A nil TagIDs leaves the current tags alone; an empty slice clears them.
	var tagIDs []int
	if req.TagIDs != nil {
		owned, err := ownedTagIDs(context.Background(), userID, req.TagIDs)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		tagIDs = owned
	}

	numericLinkID, err := strconv.Atoi(linkID)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid link ID"})
	}

	tx, err := config.DB.Begin(context.Background())
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Transaction error"})
	}
	defer tx.Rollback(context.Background())

	if err := update.exec(context.Background(), tx, linkID); err != nil {
		// The only unique index this statement can trip is the per-namespace
		// hash index, which means the path is already taken where it is moving.
		if isUniqueViolation(err) {
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "That path is already taken on the target domain"})
		}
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

	if req.TagIDs != nil {
		if err := replaceLinkTags(context.Background(), tx, numericLinkID, tagIDs); err != nil {
			log.Printf("Failed to replace tags on link %d: %v", numericLinkID, err)
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to update tags"})
		}
	}

	err = tx.Commit(context.Background())
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Commit error"})
	}

	// Both namespaces are invalidated when the link moved: the one it left
	// would otherwise keep serving it, and the one it joined may hold a
	// negative sentinel from a 404 taken while the path was free. When it did
	// not move, both resolve to the same key and it is invalidated once.
	invalidated := map[string]struct{}{}
	for _, host := range []*string{domainHost, newDomainHost} {
		key, ok := cacheKeyFor(dbUserID, routeID, host, hash)
		if !ok {
			continue
		}
		if _, done := invalidated[key]; done {
			continue
		}
		invalidated[key] = struct{}{}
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
	loadLinkTags(context.Background(), []*models.ShortLink{&link})
	loadLinkDomains(context.Background(), []*models.ShortLink{&link})

	return c.JSON(link)
}

func DeleteShortLink(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)
	linkID := c.Params("id")

	var dbUserID, routeID, domainHost *string
	var hash string
	err := config.DB.QueryRow(
		context.Background(),
		`SELECT `+linkCacheIdentity+`
		 `+linkCacheIdentityFrom+`
		 WHERE l.id = $1`,
		linkID,
	).Scan(&dbUserID, &routeID, &domainHost, &hash)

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

	if key, ok := cacheKeyFor(dbUserID, routeID, domainHost, hash); ok {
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
