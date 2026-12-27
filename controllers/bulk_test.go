package controllers

import (
	"strings"
	"testing"
	"time"
)

func TestParseImportCSVAcceptsAlternativeHeaders(t *testing.T) {
	csv := "Destination,Slug,Labels,Campaign\n" +
		"https://example.com/a,promo,\"launch; paid\",Q3\n" +
		"https://example.com/b,,,\n"

	rows, err := parseImportCSV(strings.NewReader(csv))
	if err != nil {
		t.Fatalf("Expected the file to parse, got %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("Expected 2 rows, got %d", len(rows))
	}

	first := rows[0]
	if first.number != 2 {
		t.Errorf("Expected the first data row to be line 2, got %d", first.number)
	}
	if first.values["url"] != "https://example.com/a" {
		t.Errorf("Destination did not map to url: %#v", first.values)
	}
	if first.values["hash"] != "promo" {
		t.Errorf("Slug did not map to hash: %#v", first.values)
	}
	if first.values["tags"] != "launch; paid" {
		t.Errorf("Labels did not map to tags: %#v", first.values)
	}
	if first.values["folder"] != "Q3" {
		t.Errorf("Campaign did not map to folder: %#v", first.values)
	}
}

func TestParseImportCSVStripsExcelByteOrderMark(t *testing.T) {
	rows, err := parseImportCSV(strings.NewReader("\ufeffurl\nhttps://example.com/a\n"))
	if err != nil {
		t.Fatalf("Expected a BOM-prefixed header to be understood, got %v", err)
	}
	if len(rows) != 1 || rows[0].values["url"] != "https://example.com/a" {
		t.Errorf("Unexpected rows: %#v", rows)
	}
}

func TestParseImportCSVRequiresAURLColumn(t *testing.T) {
	cases := map[string]string{
		"":                          "empty file",
		"name,folder\nfoo,bar\n":    "no url column",
		"url\n":                     "header only",
		"url\n   \n":                "no row carries a URL",
		"url,extra\n\"unterminated": "malformed quoting",
	}
	for csv, why := range cases {
		if _, err := parseImportCSV(strings.NewReader(csv)); err == nil {
			t.Errorf("Expected rejection (%s)", why)
		}
	}
}

func TestParseImportCSVRejectsOversizedFiles(t *testing.T) {
	var b strings.Builder
	b.WriteString("url\n")
	for range maxImportRows + 1 {
		b.WriteString("https://example.com/x\n")
	}

	if _, err := parseImportCSV(strings.NewReader(b.String())); err == nil {
		t.Errorf("Expected a file over %d rows to be rejected", maxImportRows)
	}
}

func TestSplitImportListAcceptsEverySeparator(t *testing.T) {
	cases := map[string][]string{
		"launch; paid":       {"launch", "paid"},
		"launch,paid|social": {"launch", "paid", "social"},
		"  spaced  ":         {"spaced"},
		"":                   nil,
		" ; ; ":              nil,
	}
	for raw, want := range cases {
		got := splitImportList(raw)
		if len(got) != len(want) {
			t.Errorf("%q: expected %v, got %v", raw, want, got)
			continue
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%q: expected %v, got %v", raw, want, got)
				break
			}
		}
	}
}

func TestParseImportDateAcceptsSpreadsheetFormats(t *testing.T) {
	want := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)

	for _, raw := range []string{"2026-12-31", "2026-12-31T00:00:00Z", "2026-12-31 00:00", "2026-12-31 00:00:00"} {
		got, err := parseImportDate(raw)
		if err != nil {
			t.Errorf("%q: %v", raw, err)
			continue
		}
		if !got.Equal(want) {
			t.Errorf("%q: expected %s, got %s", raw, want, got)
		}
	}

	if _, err := parseImportDate("31/12/2026"); err == nil {
		t.Error("Expected an ambiguous day-first date to be rejected rather than guessed")
	}
}

func TestDedupeIntsPreservesOrder(t *testing.T) {
	got := dedupeInts([]int{3, 1, 3, 2, 1})
	want := []int{3, 1, 2}

	if len(got) != len(want) {
		t.Fatalf("Expected %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Expected %v, got %v", want, got)
		}
	}
}
