package controllers

import (
	"context"
	"errors"
	"log"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"vega/config"
	"vega/models"
	"vega/utils"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

// A custom domain is worthless — and dangerous — until its owner proves control
// of it: without a challenge anyone could claim a hostname they do not own and
// have this server answer for it the moment DNS ever pointed here. Ownership is
// proven with a TXT record, and only a verified row is ever served.

const (
	// challengePrefix is prepended to the domain, so acme.com is verified by a
	// TXT record on _vega-challenge.acme.com.
	challengePrefix = "_vega-challenge"

	verificationTokenLength = 32
	dnsLookupTimeout        = 5 * time.Second
	maxDomainsPerUser       = 10
)

// domainRegex accepts a hostname of two or more labels. Single-label names
// (localhost, an intranet host) are rejected: they cannot be verified over
// public DNS and cannot be reached by a real visitor.
var domainRegex = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// resolver is swapped in tests. The zero value uses the host's resolver.
var resolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
} = net.DefaultResolver

func normalizeDomain(raw string) string {
	domain := strings.ToLower(strings.TrimSpace(raw))
	domain = strings.TrimSuffix(domain, ".")

	// Accept a pasted URL as well as a bare hostname; the difference is not one
	// users should have to think about.
	if idx := strings.Index(domain, "://"); idx != -1 {
		domain = domain[idx+3:]
	}
	domain = strings.TrimPrefix(domain, "www.")
	if idx := strings.IndexAny(domain, "/?#"); idx != -1 {
		domain = domain[:idx]
	}
	if host, _, err := net.SplitHostPort(domain); err == nil {
		domain = host
	}

	return domain
}

func challengeHost(domain string) string {
	return challengePrefix + "." + domain
}

func scanDomain(row pgx.Row) (models.CustomDomain, error) {
	var d models.CustomDomain
	err := row.Scan(&d.ID, &d.Domain, &d.VerificationToken, &d.VerifiedAt, &d.CreatedAt)
	d.VerificationHost = challengeHost(d.Domain)
	return d, err
}

const domainColumns = `id, domain, verification_token, verified_at, created_at`

func ListDomains(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	rows, err := config.DB.Query(
		context.Background(),
		`SELECT d.`+strings.ReplaceAll(domainColumns, ", ", ", d.")+`, count(l.id)
		 FROM custom_domains d
		 LEFT JOIN short_links l ON l.domain_id = d.id
		 WHERE d.user_id = $1
		 GROUP BY d.id
		 ORDER BY d.created_at ASC`,
		userID,
	)
	if err != nil {
		log.Printf("Failed to list custom domains: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}
	defer rows.Close()

	domains := []models.CustomDomain{}
	for rows.Next() {
		var d models.CustomDomain
		if err := rows.Scan(&d.ID, &d.Domain, &d.VerificationToken, &d.VerifiedAt, &d.CreatedAt, &d.LinkCount); err != nil {
			log.Printf("Failed to scan custom domain: %v", err)
			continue
		}
		d.VerificationHost = challengeHost(d.Domain)
		domains = append(domains, d)
	}

	return c.JSON(fiber.Map{"domains": domains, "challenge_prefix": challengePrefix})
}

func CreateDomain(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	var req models.CreateDomainRequest
	if err := c.Bind().JSON(&req); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid request body"})
	}

	domain := normalizeDomain(req.Domain)
	if !domainRegex.MatchString(domain) || len(domain) > 253 {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "Enter a domain like go.example.com",
		})
	}

	// Claiming a hostname this deployment already answers on would let a link
	// shadow the shortener's own routes.
	if _, isSelf := selfHosts()[domain]; isSelf {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "That domain is already used by this service",
		})
	}

	var count int
	if err := config.DB.QueryRow(
		context.Background(),
		"SELECT count(*) FROM custom_domains WHERE user_id = $1",
		userID,
	).Scan(&count); err != nil {
		log.Printf("Failed to count custom domains: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}
	if count >= maxDomainsPerUser {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
			"error": "Domain limit reached for this account",
		})
	}

	token, err := utils.GenerateRandomHash(verificationTokenLength)
	if err != nil {
		log.Printf("Failed to generate a domain verification token: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to start verification"})
	}

	created, err := scanDomain(config.DB.QueryRow(
		context.Background(),
		`INSERT INTO custom_domains (user_id, domain, verification_token)
		 VALUES ($1, $2, $3)
		 RETURNING `+domainColumns,
		userID, domain, token,
	))

	if err != nil {
		// The domain column is globally unique: a hostname can only be served by
		// one account, whoever registered it first.
		if isUniqueViolation(err) {
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "That domain is already registered"})
		}
		log.Printf("Failed to insert custom domain: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to add domain"})
	}

	return c.Status(fiber.StatusCreated).JSON(created)
}

// VerifyDomain looks for the challenge TXT record and marks the domain live if
// it is present. It is idempotent, so a user can retry while DNS propagates.
func VerifyDomain(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	domainID, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid domain ID"})
	}

	domain, err := scanDomain(config.DB.QueryRow(
		context.Background(),
		`SELECT `+domainColumns+` FROM custom_domains WHERE id = $1 AND user_id = $2`,
		domainID, userID,
	))

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Domain not found"})
		}
		log.Printf("Failed to load custom domain %d: %v", domainID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	if domain.VerifiedAt != nil {
		return c.JSON(domain)
	}

	ctx, cancel := context.WithTimeout(context.Background(), dnsLookupTimeout)
	defer cancel()

	records, err := resolver.LookupTXT(ctx, domain.VerificationHost)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "No TXT record found at " + domain.VerificationHost + " yet. DNS changes can take a few minutes.",
		})
	}

	if !containsToken(records, domain.VerificationToken) {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"error": "The TXT record at " + domain.VerificationHost + " does not match the expected token",
		})
	}

	verified, err := scanDomain(config.DB.QueryRow(
		context.Background(),
		`UPDATE custom_domains SET verified_at = now() WHERE id = $1 AND user_id = $2 RETURNING `+domainColumns,
		domainID, userID,
	))
	if err != nil {
		log.Printf("Failed to mark domain %d verified: %v", domainID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to save verification"})
	}

	return c.JSON(verified)
}

// containsToken tolerates the quoting and whitespace resolvers add around long
// TXT values, and the fact that a host may carry several unrelated records.
func containsToken(records []string, token string) bool {
	for _, record := range records {
		if strings.TrimSpace(strings.Trim(strings.TrimSpace(record), `"`)) == token {
			return true
		}
	}
	return false
}

// DeleteDomain removes the domain. Its links survive with domain_id NULL, so
// they keep resolving under the owner's route ID rather than disappearing.
func DeleteDomain(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	domainID, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid domain ID"})
	}

	var domain string
	hashes := []string{}
	rows, err := config.DB.Query(
		context.Background(),
		`SELECT d.domain, l.hash
		 FROM custom_domains d
		 LEFT JOIN short_links l ON l.domain_id = d.id
		 WHERE d.id = $1 AND d.user_id = $2`,
		domainID, userID,
	)
	if err != nil {
		log.Printf("Failed to load domain %d for deletion: %v", domainID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}
	for rows.Next() {
		var host string
		var hash *string
		if err := rows.Scan(&host, &hash); err != nil {
			continue
		}
		domain = host
		if hash != nil {
			hashes = append(hashes, *hash)
		}
	}
	rows.Close()

	if domain == "" {
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Domain not found"})
	}

	if _, err := config.DB.Exec(
		context.Background(),
		"DELETE FROM custom_domains WHERE id = $1 AND user_id = $2",
		domainID, userID,
	); err != nil {
		log.Printf("Failed to delete domain %d: %v", domainID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to delete domain"})
	}

	// Every link that lived here is now cached under a host that no longer
	// resolves, and is reachable at a different key.
	keys := make([]string, 0, len(hashes))
	for _, hash := range hashes {
		keys = append(keys, domainLinkCacheKey(domain, hash))
	}
	deleteCacheKeys(context.Background(), keys...)
	scheduleCacheKeyDeletion(keys...)
	invalidateRouteCacheForUser(context.Background(), userID)

	return c.JSON(fiber.Map{"message": "Domain deleted"})
}

// verifiedDomainForUser resolves a caller-supplied domain ID to a hostname,
// rejecting domains the caller does not own or has not verified.
func verifiedDomainForUser(ctx context.Context, userID string, domainID int) (string, error) {
	var domain string
	err := config.DB.QueryRow(
		ctx,
		"SELECT domain FROM custom_domains WHERE id = $1 AND user_id = $2 AND verified_at IS NOT NULL",
		domainID, userID,
	).Scan(&domain)

	return domain, err
}

// loadLinkDomains resolves domain_id to the hostname for a page of links, so
// the client can render a full URL without asking for the domain list first.
func loadLinkDomains(ctx context.Context, links []*models.ShortLink) {
	byDomainID := map[int][]*models.ShortLink{}
	for _, link := range links {
		if link.DomainID != nil {
			byDomainID[*link.DomainID] = append(byDomainID[*link.DomainID], link)
		}
	}
	if len(byDomainID) == 0 {
		return
	}

	ids := make([]int, 0, len(byDomainID))
	for id := range byDomainID {
		ids = append(ids, id)
	}

	rows, err := config.DB.Query(ctx, "SELECT id, domain FROM custom_domains WHERE id = ANY($1)", ids)
	if err != nil {
		log.Printf("Warning: Failed to resolve custom domains for %d link(s): %v", len(links), err)
		return
	}
	defer rows.Close()

	for rows.Next() {
		var id int
		var domain string
		if err := rows.Scan(&id, &domain); err != nil {
			continue
		}
		for _, link := range byDomainID[id] {
			link.Domain = &domain
		}
	}
}
