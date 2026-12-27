package controllers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func strPtr(s string) *string { return &s }

func TestLinkUpdateSkipsOmittedFields(t *testing.T) {
	u := &linkUpdate{}
	u.setNullableString("og_title", nil)
	u.setNullableString("og_description", nil)

	if len(u.assignments) != 0 {
		t.Errorf("Expected omitted fields to produce no assignments, got %v", u.assignments)
	}
}

func TestLinkUpdateClearsOnEmptyString(t *testing.T) {
	u := &linkUpdate{}
	u.setNullableString("og_title", strPtr(""))

	if len(u.assignments) != 1 || u.assignments[0] != "og_title = $1" {
		t.Fatalf("Unexpected assignments: %v", u.assignments)
	}
	if len(u.args) != 1 || u.args[0] != nil {
		t.Errorf("Expected an empty string to be stored as NULL, got %#v", u.args)
	}
}

func TestLinkUpdateNumbersPlaceholdersInOrder(t *testing.T) {
	u := &linkUpdate{}
	u.setNullableString("og_title", strPtr("hello"))
	u.set("is_one_time", true)
	u.setNullableString("fallback_url", strPtr("https://example.com"))

	want := "og_title = $1, is_one_time = $2, fallback_url = $3"
	if got := strings.Join(u.assignments, ", "); got != want {
		t.Errorf("Expected %q, got %q", want, got)
	}

	if len(u.args) != 3 {
		t.Fatalf("Expected 3 args, got %d", len(u.args))
	}
	if u.args[0] != "hello" || u.args[1] != true || u.args[2] != "https://example.com" {
		t.Errorf("Unexpected args: %#v", u.args)
	}
}

func TestLinkUpdateExecIsNoOpWhenEmpty(t *testing.T) {
	u := &linkUpdate{}
	if err := u.exec(t.Context(), nil, "1"); err != nil {
		t.Errorf("Expected an empty update to be a no-op, got %v", err)
	}
}

func TestCacheKeyFor(t *testing.T) {
	userID := "google-sub-1"
	routeID := "alice"

	domain := "go.acme.com"

	tests := []struct {
		name    string
		userID  *string
		routeID *string
		domain  *string
		hash    string
		want    string
		wantOK  bool
	}{
		{"anonymous link", nil, nil, nil, "abc1234", "link:r:abc1234", true},
		{"member link", &userID, &routeID, nil, "promo", "link:@alice:promo", true},
		{"owner without a route ID is unreachable", &userID, nil, nil, "promo", "", false},
		// A link on a custom domain is only reachable through that host, so the
		// host wins over the route ID even when the owner has one.
		{"custom domain link", &userID, &routeID, &domain, "promo", "link:d:go.acme.com:promo", true},
		{"custom domain link without a route ID", &userID, nil, &domain, "promo", "link:d:go.acme.com:promo", true},
	}

	for _, tc := range tests {
		got, ok := cacheKeyFor(tc.userID, tc.routeID, tc.domain, tc.hash)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("%s: expected (%q, %v), got (%q, %v)", tc.name, tc.want, tc.wantOK, got, ok)
		}
	}
}

func TestCacheKeyFormatsMatchRedirectLookups(t *testing.T) {
	if got := anonymousLinkCacheKey("xyz"); got != "link:r:xyz" {
		t.Errorf("Expected link:r:xyz, got %s", got)
	}
	if got := memberLinkCacheKey("bob", "xyz"); got != "link:@bob:xyz" {
		t.Errorf("Expected link:@bob:xyz, got %s", got)
	}
	if got := domainLinkCacheKey("Go.Acme.com", "xyz"); got != "link:d:go.acme.com:xyz" {
		t.Errorf("Expected link:d:go.acme.com:xyz, got %s", got)
	}
}

func TestCustomHashRegexRejectsUnsafeInput(t *testing.T) {
	valid := []string{"promo", "Summer-2026", "a", "black_friday", strings.Repeat("a", 64)}
	for _, h := range valid {
		if !customHashRegex.MatchString(h) {
			t.Errorf("Expected %q to be accepted", h)
		}
	}

	invalid := map[string]string{
		"":                        "empty",
		"my promo":                "contains a space",
		"a%41":                    "percent-escape would be mangled by PathUnescape on redirect",
		"..":                      "path traversal shape",
		"promo/extra":             "path separator",
		"promo?x=1":               "query separator",
		"promo#frag":              "fragment separator",
		"pro.mo":                  "dot",
		"促銷":                      "non-ASCII",
		strings.Repeat("a", 65):   "longer than the limit",
		strings.Repeat("a", 1000): "far longer than the column",
	}
	for h, why := range invalid {
		if customHashRegex.MatchString(h) {
			t.Errorf("Expected %q to be rejected (%s)", h, why)
		}
	}
}

func TestParseLinkFiltersRejectsUnknownSortAndOrder(t *testing.T) {
	app := fiber.New()

	var gotErr string
	var gotFilters linkFilters
	app.Get("/", func(c fiber.Ctx) error {
		f, err := parseLinkFilters(c)
		if err != nil {
			gotErr = err.Error()
		} else {
			gotErr = ""
			gotFilters = f
		}
		return c.SendString("ok")
	})

	tests := []struct {
		query   string
		wantErr bool
	}{
		{"", false},
		{"?sort=created_at&order=asc", false},
		{"?sort=hash&order=desc", false},
		{"?sort=expires_at", false},
		{"?status=paused", false},
		// An injection attempt must be rejected, not interpolated.
		{"?sort=created_at%3BDROP%20TABLE%20short_links--", true},
		{"?sort=password_hash", true},
		{"?order=asc,id", true},
		{"?status=deleted", true},
	}

	for _, tc := range tests {
		if _, err := app.Test(httptest.NewRequest(http.MethodGet, "/"+tc.query, nil)); err != nil {
			t.Fatal(err)
		}
		if tc.wantErr && gotErr == "" {
			t.Errorf("%q: expected an error", tc.query)
		}
		if !tc.wantErr && gotErr != "" {
			t.Errorf("%q: unexpected error %q", tc.query, gotErr)
		}
	}

	_ = gotFilters
}

func TestLinkFiltersBuildPlaceholdersInOrder(t *testing.T) {
	f := linkFilters{sort: "created_at", order: "desc", status: "all"}

	where, args := f.where([]any{"user-1"})
	if where != "user_id = $1" {
		t.Errorf("Expected a bare owner clause, got %q", where)
	}
	if len(args) != 1 {
		t.Errorf("Expected 1 arg, got %d", len(args))
	}

	f.search = "promo"
	where, args = f.where([]any{"user-1"})
	want := "user_id = $1 AND (hash ILIKE $2 OR original_url ILIKE $2)"
	if where != want {
		t.Errorf("Expected %q, got %q", want, where)
	}
	if len(args) != 2 || args[1] != "%promo%" {
		t.Errorf("Expected a wildcarded search arg, got %#v", args)
	}

	f.status = "active"
	where, _ = f.where([]any{"user-1"})
	if !strings.Contains(where, "is_active = true") || !strings.Contains(where, "expires_at > now()") {
		t.Errorf("Expected the active filter to exclude expired links, got %q", where)
	}
}

func TestLinkFiltersOrderByIsWhitelisted(t *testing.T) {
	f := linkFilters{sort: "hash", order: "asc", status: "all"}
	want := "ORDER BY hash asc NULLS LAST, id asc"
	if got := f.orderBy(); got != want {
		t.Errorf("Expected %q, got %q", want, got)
	}
}

// parseFiltersFromQuery runs parseLinkFilters against a real request, which is
// the only way to exercise fiber.Query's parsing alongside our validation.
func parseFiltersFromQuery(t *testing.T, query string) (linkFilters, error) {
	t.Helper()

	app := fiber.New()

	var filters linkFilters
	var parseErr error
	app.Get("/", func(c fiber.Ctx) error {
		filters, parseErr = parseLinkFilters(c)
		return c.SendString("ok")
	})

	if _, err := app.Test(httptest.NewRequest(http.MethodGet, "/"+query, nil)); err != nil {
		t.Fatal(err)
	}

	return filters, parseErr
}
