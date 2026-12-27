package controllers

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"vega/config"
	"vega/models"
	"vega/urlcheck"
)

// A shortener that accepts any http(s) string is a phishing relay with a
// friendly domain in front of it, and one that accepts its own hostnames is a
// redirect loop generator. Everything a user can point a link at goes through
// this file first.

// urlField pairs a destination with the label the user knows it by, so one
// validation pass can name the offending field instead of failing anonymously.
type urlField struct {
	Label string
	URL   string
}

var safeBrowsing = urlcheck.New()

// parseDestination applies every check that needs nothing but the string
// itself. The returned URL is only used for its host.
func parseDestination(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("is required")
	}

	// A control character in the middle of a URL is either a paste accident or
	// an attempt to break out of a header or an HTML attribute downstream.
	if strings.ContainsFunc(raw, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return nil, fmt.Errorf("must not contain control characters")
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("is not a valid URL")
	}

	// Whitelisting the scheme is what keeps javascript:, data: and intent: out.
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		return nil, fmt.Errorf("must start with http:// or https://")
	}

	host := destinationHost(parsed)
	if host == "" {
		return nil, fmt.Errorf("must include a hostname")
	}

	// https://apple.com@evil.example reads as Apple to a human and resolves to
	// evil.example in a browser. There is no legitimate use for it here.
	if parsed.User != nil {
		return nil, fmt.Errorf("must not embed credentials before the hostname")
	}

	return parsed, nil
}

// destinationHost normalises a URL's host for comparison: lowercased, port
// stripped, and without the trailing dot of a fully qualified name.
func destinationHost(u *url.URL) string {
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return strings.TrimSuffix(host, ".")
}

// selfHosts are the hostnames this deployment answers on. Pointing a link at
// one of them makes the redirect resolve back into the shortener, which is at
// best a wasted hop and at worst an unbounded loop between two links.
func selfHosts() map[string]struct{} {
	hosts := map[string]struct{}{}

	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if !strings.Contains(raw, "//") {
			raw = "//" + raw
		}
		if parsed, err := url.Parse(raw); err == nil {
			if host := destinationHost(parsed); host != "" {
				hosts[host] = struct{}{}
			}
		}
	}

	add(os.Getenv("FRONTEND_URL"))
	add(os.Getenv("PUBLIC_BASE_URL"))
	for _, extra := range strings.Split(os.Getenv("SELF_HOSTS"), ",") {
		add(extra)
	}

	return hosts
}

// blockedHostSuffixes is an operator-managed denylist. Unlike the self-host
// check it matches subdomains too, because a domain worth blocking is worth
// blocking under every label its owner can mint.
func blockedHostSuffixes() []string {
	raw := os.Getenv("BLOCKED_URL_HOSTS")
	if strings.TrimSpace(raw) == "" {
		return nil
	}

	suffixes := []string{}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(entry), ".")))
		if entry != "" {
			suffixes = append(suffixes, entry)
		}
	}

	return suffixes
}

func hostMatchesSuffix(host, suffix string) bool {
	return host == suffix || strings.HasSuffix(host, "."+suffix)
}

// blockPrivateDestinations is opt-in. A redirect to 10.0.0.1 is followed by the
// visitor's browser, not by this server, so it is a policy choice rather than an
// SSRF fix — and turning it on by default would break every local install.
func blockPrivateDestinations() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("BLOCK_PRIVATE_DESTINATIONS")), "true")
}

func isPrivateHost(host string) bool {
	ip := net.ParseIP(host)
	if ip == nil {
		// Not a literal address. "localhost" is the one name worth special
		// casing; anything else needs DNS, which is not this function's job.
		return host == "localhost" || strings.HasSuffix(host, ".localhost")
	}

	return ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
}

// validateDestinations checks every supplied field and returns a message ready
// to hand back to the caller. Fields with an empty URL are skipped, so optional
// destinations can be passed unconditionally.
func validateDestinations(ctx context.Context, fields ...urlField) error {
	type checked struct {
		label string
		host  string
		url   string
	}

	own := selfHosts()
	denied := blockedHostSuffixes()
	checkPrivate := blockPrivateDestinations()

	parsed := make([]checked, 0, len(fields))
	for _, field := range fields {
		if strings.TrimSpace(field.URL) == "" {
			continue
		}

		u, err := parseDestination(field.URL)
		if err != nil {
			return fmt.Errorf("%s %s", field.Label, err)
		}

		host := destinationHost(u)

		if _, isSelf := own[host]; isSelf {
			return fmt.Errorf("%s cannot point back at %s, which would redirect in a loop", field.Label, host)
		}

		for _, suffix := range denied {
			if hostMatchesSuffix(host, suffix) {
				return fmt.Errorf("%s points at a blocked domain (%s)", field.Label, host)
			}
		}

		if checkPrivate && isPrivateHost(host) {
			return fmt.Errorf("%s cannot point at a private or loopback address (%s)", field.Label, host)
		}

		parsed = append(parsed, checked{label: field.Label, host: host, url: strings.TrimSpace(field.URL)})
	}

	if len(parsed) == 0 {
		return nil
	}

	hosts := make([]string, 0, len(parsed))
	for _, p := range parsed {
		hosts = append(hosts, p.host)
	}

	if match := customDomainLoop(ctx, hosts); match != "" {
		for _, p := range parsed {
			if p.host == match {
				return fmt.Errorf("%s cannot point back at %s, a host served by this shortener", p.label, match)
			}
		}
	}

	// Screening is last so a network round-trip only happens for URLs that are
	// otherwise acceptable.
	if safeBrowsing.Enabled() {
		urls := make([]string, 0, len(parsed))
		for _, p := range parsed {
			urls = append(urls, p.url)
		}

		verdicts := safeBrowsing.ScreenOrLogOpen(ctx, urls)
		for _, p := range parsed {
			if threat, flagged := verdicts[p.url]; flagged {
				return fmt.Errorf("%s was flagged as unsafe (%s)", p.label, describeThreat(threat))
			}
		}
	}

	return nil
}

func describeThreat(threatType string) string {
	switch threatType {
	case "SOCIAL_ENGINEERING":
		return "phishing or deceptive content"
	case "MALWARE":
		return "malware"
	case "UNWANTED_SOFTWARE":
		return "unwanted software"
	case "POTENTIALLY_HARMFUL_APPLICATION":
		return "a potentially harmful application"
	default:
		return "unsafe content"
	}
}

// customDomainLoop catches the self-host case configuration cannot know about:
// a hostname some user has attached to this installation. Serving a redirect to
// one of those lands right back here. It returns the offending host, or "".
func customDomainLoop(ctx context.Context, hosts []string) string {
	if config.DB == nil || len(hosts) == 0 {
		return ""
	}

	var match string
	// No row is the common case; anything else is a database problem that
	// should not block a link every other check accepted.
	if err := config.DB.QueryRow(
		ctx,
		"SELECT lower(domain) FROM custom_domains WHERE lower(domain) = ANY($1) LIMIT 1",
		hosts,
	).Scan(&match); err != nil {
		return ""
	}

	return match
}

// collectLinkDestinations gathers every URL a single link can send a visitor
// to. Empty entries are included and skipped by validateDestinations, so
// callers can pass optional fields unconditionally.
func collectLinkDestinations(
	original string,
	fallback, ios, android, desktop *string,
	abDestinations []models.ABDestination,
	geoRules []models.GeoRule,
) []urlField {
	fields := []urlField{{Label: "Destination URL", URL: original}}

	for _, optional := range []struct {
		label string
		value *string
	}{
		{"Fallback URL", fallback},
		{"iOS URL", ios},
		{"Android URL", android},
		{"Desktop URL", desktop},
	} {
		if optional.value != nil {
			fields = append(fields, urlField{Label: optional.label, URL: *optional.value})
		}
	}

	for i, dest := range abDestinations {
		fields = append(fields, urlField{Label: fmt.Sprintf("A/B destination %d", i+1), URL: dest.URL})
	}

	for _, rule := range geoRules {
		label := "Geo rule URL"
		if code := strings.TrimSpace(rule.CountryCode); code != "" {
			label = fmt.Sprintf("Geo rule URL for %s", strings.ToUpper(code))
		}
		fields = append(fields, urlField{Label: label, URL: rule.URL})
	}

	return fields
}

// createDestinationFields and updateDestinationFields adapt the two request
// shapes onto collectLinkDestinations. They mirror the rule the write paths
// already follow: an A/B or geo list only matters while its feature is on.
func createDestinationFields(req models.CreateLinkRequest) []urlField {
	var abDestinations []models.ABDestination
	if req.IsABTest {
		abDestinations = req.ABDestinations
	}

	var geoRules []models.GeoRule
	if req.IsGeoTargeted {
		geoRules = req.GeoRules
	}

	return collectLinkDestinations(
		req.OriginalURL,
		req.FallbackURL, req.IOSURL, req.AndroidURL, req.DesktopURL,
		abDestinations, geoRules,
	)
}

func updateDestinationFields(req models.UpdateLinkRequest) []urlField {
	original := ""
	if req.OriginalURL != nil {
		original = *req.OriginalURL
	}

	return collectLinkDestinations(
		original,
		req.FallbackURL, req.IOSURL, req.AndroidURL, req.DesktopURL,
		req.ABDestinations, req.GeoRules,
	)
}
