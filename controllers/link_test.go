package controllers

import (
	"strings"
	"testing"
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

	tests := []struct {
		name    string
		userID  *string
		routeID *string
		hash    string
		want    string
		wantOK  bool
	}{
		{"anonymous link", nil, nil, "abc1234", "link:r:abc1234", true},
		{"member link", &userID, &routeID, "promo", "link:@alice:promo", true},
		{"owner without a route ID is unreachable", &userID, nil, "promo", "", false},
	}

	for _, tc := range tests {
		got, ok := cacheKeyFor(tc.userID, tc.routeID, tc.hash)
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
}
