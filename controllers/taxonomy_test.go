package controllers

import (
	"strings"
	"testing"
)

func TestNormalizeTaxonomyNameRejectsUnusableNames(t *testing.T) {
	if got, err := normalizeTaxonomyName("  Launch  ", maxTagNameLength); err != nil || got != "Launch" {
		t.Errorf("Expected a trimmed name, got %q / %v", got, err)
	}

	invalid := map[string]string{
		"":                                      "empty",
		"   ":                                   "whitespace only",
		"paid,social":                           "comma is the CSV importer's separator",
		"paid;social":                           "semicolon is a separator too",
		"paid|social":                           "pipe is a separator too",
		"bad\tname":                             "control character",
		strings.Repeat("a", maxTagNameLength+1): "longer than the column",
	}
	for name, why := range invalid {
		if _, err := normalizeTaxonomyName(name, maxTagNameLength); err == nil {
			t.Errorf("Expected %q to be rejected (%s)", name, why)
		}
	}
}

func TestFolderNamesAllowMoreRoomThanTags(t *testing.T) {
	name := strings.Repeat("a", 50)

	if _, err := normalizeTaxonomyName(name, maxFolderNameLength); err != nil {
		t.Errorf("Expected a 50-character folder name to be accepted, got %v", err)
	}
	if _, err := normalizeTaxonomyName(name, maxTagNameLength); err == nil {
		t.Error("Expected the same name to be too long for a tag")
	}
}

func TestParseLinkFiltersReadsOrganisationalFilters(t *testing.T) {
	cases := []struct {
		query        string
		wantTag      int
		wantFolder   int
		wantUnfiled  bool
		wantNoDomain bool
		wantErr      bool
	}{
		{query: "", wantTag: 0, wantFolder: 0},
		{query: "?tag=4", wantTag: 4},
		{query: "?folder=9", wantFolder: 9},
		{query: "?folder=none", wantUnfiled: true},
		{query: "?domain=none", wantNoDomain: true},
		{query: "?folder=all", wantFolder: 0},
		// "none" is meaningless for tags: an untagged link has no tag row to match.
		{query: "?tag=none", wantErr: true},
		{query: "?tag=abc", wantErr: true},
		{query: "?folder=-1", wantErr: true},
		{query: "?domain=1%3BDROP%20TABLE%20short_links", wantErr: true},
	}

	for _, tc := range cases {
		f, err := parseFiltersFromQuery(t, tc.query)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%q: expected an error", tc.query)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: unexpected error %v", tc.query, err)
			continue
		}

		if got := derefInt(f.tagID); got != tc.wantTag {
			t.Errorf("%q: expected tag %d, got %d", tc.query, tc.wantTag, got)
		}
		if got := derefInt(f.folderID); got != tc.wantFolder {
			t.Errorf("%q: expected folder %d, got %d", tc.query, tc.wantFolder, got)
		}
		if f.unfiled != tc.wantUnfiled {
			t.Errorf("%q: expected unfiled %v, got %v", tc.query, tc.wantUnfiled, f.unfiled)
		}
		if f.noDomain != tc.wantNoDomain {
			t.Errorf("%q: expected noDomain %v, got %v", tc.query, tc.wantNoDomain, f.noDomain)
		}
	}
}

func TestLinkFiltersBuildTagAndFolderClauses(t *testing.T) {
	tagID, folderID := 4, 9
	f := linkFilters{sort: "created_at", order: "desc", status: "all", tagID: &tagID, folderID: &folderID}

	where, args := f.where([]any{"user-1"})

	want := "user_id = $1 AND EXISTS (SELECT 1 FROM link_tags lt WHERE lt.link_id = short_links.id AND lt.tag_id = $2) AND folder_id = $3"
	if where != want {
		t.Errorf("Expected %q, got %q", want, where)
	}
	if len(args) != 3 || args[1] != tagID || args[2] != folderID {
		t.Errorf("Expected the IDs to be bound as parameters, got %#v", args)
	}

	f = linkFilters{sort: "created_at", order: "desc", status: "all", unfiled: true, noDomain: true}
	where, args = f.where([]any{"user-1"})
	if !strings.Contains(where, "folder_id IS NULL") || !strings.Contains(where, "domain_id IS NULL") {
		t.Errorf("Expected NULL clauses for the \"none\" selections, got %q", where)
	}
	if len(args) != 1 {
		t.Errorf("Expected the NULL clauses to bind no parameters, got %#v", args)
	}
}

func derefInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}
