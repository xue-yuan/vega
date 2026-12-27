package controllers

import (
	"strings"
	"testing"

	"vega/models"
)

func TestParseDestinationRejectsUnsafeInput(t *testing.T) {
	valid := []string{
		"https://example.com",
		"http://example.com/path?query=1#frag",
		"HTTPS://Example.COM/",
		"https://sub.example.co.uk:8443/x",
	}
	for _, raw := range valid {
		if _, err := parseDestination(raw); err != nil {
			t.Errorf("Expected %q to be accepted, got %v", raw, err)
		}
	}

	invalid := map[string]string{
		"":                             "empty",
		"   ":                          "whitespace only",
		"javascript:alert(1)":          "script scheme",
		"data:text/html;base64,PHN2Zz": "data scheme",
		"//example.com":                "scheme-relative, no scheme at all",
		"ftp://example.com":            "unsupported scheme",
		"https://":                     "no host",
		"example.com":                  "bare host with no scheme",
		"https://apple.com@evil.test":  "userinfo disguises the real host",
		"https://exa\nmple.com":        "control character",
	}
	for raw, why := range invalid {
		if _, err := parseDestination(raw); err == nil {
			t.Errorf("Expected %q to be rejected (%s)", raw, why)
		}
	}
}

func TestDestinationHostNormalises(t *testing.T) {
	cases := map[string]string{
		"https://Example.COM/path": "example.com",
		"https://example.com.:443": "example.com",
		"http://[::1]:8080/":       "::1",
	}
	for raw, want := range cases {
		u, err := parseDestination(raw)
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if got := destinationHost(u); got != want {
			t.Errorf("%q: expected host %q, got %q", raw, want, got)
		}
	}
}

func TestValidateDestinationsRejectsRedirectLoops(t *testing.T) {
	t.Setenv("FRONTEND_URL", "https://vega.example")
	t.Setenv("PUBLIC_BASE_URL", "https://go.vega.example")
	t.Setenv("SELF_HOSTS", "alias.vega.example")
	t.Setenv("BLOCKED_URL_HOSTS", "")
	t.Setenv("BLOCK_PRIVATE_DESTINATIONS", "")

	loops := []string{
		"https://vega.example/r/abc",
		"https://go.vega.example/@me/promo",
		"http://ALIAS.vega.example/x",
	}
	for _, raw := range loops {
		err := validateDestinations(t.Context(), urlField{Label: "Destination URL", URL: raw})
		if err == nil {
			t.Errorf("Expected %q to be rejected as a redirect loop", raw)
			continue
		}
		if !strings.Contains(err.Error(), "redirect in a loop") {
			t.Errorf("%q: expected a loop error, got %v", raw, err)
		}
	}

	// A different host under the same registrable domain is a real destination.
	if err := validateDestinations(t.Context(), urlField{Label: "Destination URL", URL: "https://blog.vega.example/post"}); err != nil {
		t.Errorf("Expected an unrelated subdomain to be accepted, got %v", err)
	}
}

func TestValidateDestinationsNamesTheOffendingField(t *testing.T) {
	t.Setenv("FRONTEND_URL", "https://vega.example")

	err := validateDestinations(
		t.Context(),
		urlField{Label: "Destination URL", URL: "https://example.com"},
		urlField{Label: "iOS URL", URL: "javascript:alert(1)"},
	)
	if err == nil {
		t.Fatal("Expected the bad iOS URL to be rejected")
	}
	if !strings.HasPrefix(err.Error(), "iOS URL") {
		t.Errorf("Expected the error to name the iOS field, got %q", err)
	}
}

func TestValidateDestinationsSkipsEmptyOptionalFields(t *testing.T) {
	t.Setenv("FRONTEND_URL", "https://vega.example")

	err := validateDestinations(
		t.Context(),
		urlField{Label: "Destination URL", URL: "https://example.com"},
		urlField{Label: "Fallback URL", URL: ""},
		urlField{Label: "Android URL", URL: "   "},
	)
	if err != nil {
		t.Errorf("Expected empty optional fields to be skipped, got %v", err)
	}
}

func TestBlockedHostSuffixesMatchSubdomains(t *testing.T) {
	t.Setenv("FRONTEND_URL", "https://vega.example")
	t.Setenv("BLOCKED_URL_HOSTS", " evil.test , .spam.test ")

	blocked := []string{"https://evil.test/x", "https://login.evil.test/x", "https://a.b.spam.test/"}
	for _, raw := range blocked {
		if err := validateDestinations(t.Context(), urlField{Label: "Destination URL", URL: raw}); err == nil {
			t.Errorf("Expected %q to be blocked", raw)
		}
	}

	// A domain that merely ends with the same letters is not a subdomain.
	if err := validateDestinations(t.Context(), urlField{Label: "Destination URL", URL: "https://notevil.test/x"}); err != nil {
		t.Errorf("Expected notevil.test to be accepted, got %v", err)
	}
}

func TestPrivateDestinationsAreAllowedUnlessOptedIn(t *testing.T) {
	t.Setenv("FRONTEND_URL", "https://vega.example")
	t.Setenv("BLOCKED_URL_HOSTS", "")

	private := []string{"http://localhost:3000/x", "http://127.0.0.1/x", "http://10.1.2.3/x", "http://[::1]/x"}

	t.Setenv("BLOCK_PRIVATE_DESTINATIONS", "")
	for _, raw := range private {
		if err := validateDestinations(t.Context(), urlField{Label: "Destination URL", URL: raw}); err != nil {
			t.Errorf("Expected %q to be allowed by default, got %v", raw, err)
		}
	}

	t.Setenv("BLOCK_PRIVATE_DESTINATIONS", "true")
	for _, raw := range private {
		if err := validateDestinations(t.Context(), urlField{Label: "Destination URL", URL: raw}); err == nil {
			t.Errorf("Expected %q to be rejected when the guard is on", raw)
		}
	}
	if err := validateDestinations(t.Context(), urlField{Label: "Destination URL", URL: "https://example.com"}); err != nil {
		t.Errorf("Expected a public host to stay allowed, got %v", err)
	}
}

func TestCollectLinkDestinationsCoversEveryReachableURL(t *testing.T) {
	fallback := "https://fallback.test"
	ios := ""

	fields := collectLinkDestinations(
		"https://example.com",
		&fallback, &ios, nil, nil,
		[]models.ABDestination{{URL: "https://a.test", Weight: 1}, {URL: "https://b.test", Weight: 1}},
		[]models.GeoRule{{CountryCode: "tw", URL: "https://tw.test"}},
	)

	labels := make([]string, len(fields))
	for i, f := range fields {
		labels[i] = f.Label
	}

	want := []string{
		"Destination URL", "Fallback URL", "iOS URL",
		"A/B destination 1", "A/B destination 2", "Geo rule URL for TW",
	}
	if len(labels) != len(want) {
		t.Fatalf("Expected %d fields, got %d (%v)", len(want), len(labels), labels)
	}
	for i := range want {
		if labels[i] != want[i] {
			t.Errorf("Field %d: expected %q, got %q", i, want[i], labels[i])
		}
	}
}
