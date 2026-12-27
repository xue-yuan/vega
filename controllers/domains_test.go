package controllers

import (
	"strings"
	"testing"
)

func TestNormalizeDomainAcceptsWhatUsersActuallyPaste(t *testing.T) {
	cases := map[string]string{
		"go.acme.com":                 "go.acme.com",
		"  GO.Acme.COM  ":             "go.acme.com",
		"https://go.acme.com/":        "go.acme.com",
		"http://www.go.acme.com/path": "go.acme.com",
		"go.acme.com.":                "go.acme.com",
		"go.acme.com:8443":            "go.acme.com",
		"go.acme.com/spring?utm=x":    "go.acme.com",
		"www.acme.com":                "acme.com",
	}
	for raw, want := range cases {
		if got := normalizeDomain(raw); got != want {
			t.Errorf("%q: expected %q, got %q", raw, want, got)
		}
	}
}

func TestDomainRegexRequiresARoutableName(t *testing.T) {
	valid := []string{"acme.com", "go.acme.com", "a-b.example.co.uk", "x1.y2.test"}
	for _, domain := range valid {
		if !domainRegex.MatchString(domain) {
			t.Errorf("Expected %q to be accepted", domain)
		}
	}

	invalid := map[string]string{
		"localhost":     "single label, cannot be verified over public DNS",
		"acme":          "single label",
		"-acme.com":     "label starts with a hyphen",
		"acme-.com":     "label ends with a hyphen",
		"acme..com":     "empty label",
		"acme.c":        "TLD too short",
		"acme.com/path": "not a bare hostname",
		"192.168.0.1":   "numeric TLD is not a domain",
		"go.acme.com ":  "trailing space (normalize first)",
		"促銷.com":        "non-ASCII, punycode is expected instead",
	}
	for domain, why := range invalid {
		if domainRegex.MatchString(domain) {
			t.Errorf("Expected %q to be rejected (%s)", domain, why)
		}
	}
}

func TestChallengeHostIsDerivedFromTheDomain(t *testing.T) {
	if got := challengeHost("go.acme.com"); got != "_vega-challenge.go.acme.com" {
		t.Errorf("Unexpected challenge host: %s", got)
	}
}

func TestContainsTokenToleratesResolverQuoting(t *testing.T) {
	token := "abc123"

	matching := [][]string{
		{token},
		{`"` + token + `"`},
		{"  " + token + "  "},
		{"v=spf1 -all", "unrelated", token},
	}
	for _, records := range matching {
		if !containsToken(records, token) {
			t.Errorf("Expected %v to match %q", records, token)
		}
	}

	notMatching := [][]string{
		{},
		{"abc124"},
		{token + "extra"},
		{"v=spf1 -all"},
	}
	for _, records := range notMatching {
		if containsToken(records, token) {
			t.Errorf("Expected %v not to match %q", records, token)
		}
	}
}

func TestSanitizeFilenamePartCannotBreakOutOfTheHeader(t *testing.T) {
	got := sanitizeFilenamePart(`ab"; drop`)
	if strings.ContainsAny(got, `";\ `) {
		t.Errorf("Expected quoting characters to be stripped, got %q", got)
	}
	if sanitizeFilenamePart("") != "link" {
		t.Error("Expected an empty hash to fall back to a fixed name")
	}
	if got := sanitizeFilenamePart("Summer_2026-x"); got != "Summer_2026-x" {
		t.Errorf("Expected a normal hash to pass through, got %q", got)
	}
}
