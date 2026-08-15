package controllers

import (
	"errors"
	"testing"
	"time"
)

func TestTrendWindowUsesUTCDates(t *testing.T) {
	taipei := time.FixedZone("CST", 8*60*60)

	start, dates := trendWindow(time.Date(2026, 8, 15, 7, 30, 0, 0, taipei))

	if got := start.Format(time.RFC3339); got != "2026-08-08T00:00:00Z" {
		t.Errorf("Expected window to start at 2026-08-08T00:00:00Z, got %s", got)
	}
	if start.Location() != time.UTC {
		t.Errorf("Expected UTC start, got %s", start.Location())
	}

	want := []string{
		"2026-08-08", "2026-08-09", "2026-08-10", "2026-08-11",
		"2026-08-12", "2026-08-13", "2026-08-14",
	}
	if len(dates) != len(want) {
		t.Fatalf("Expected %d dates, got %d", len(want), len(dates))
	}
	for i := range want {
		if dates[i] != want[i] {
			t.Errorf("dates[%d]: expected %s, got %s", i, want[i], dates[i])
		}
	}
}

func TestTrendWindowEndsOnCurrentUTCDate(t *testing.T) {
	zones := map[string]*time.Location{
		"UTC":         time.UTC,
		"UTC+13":      time.FixedZone("NZDT", 13*60*60),
		"UTC-11":      time.FixedZone("SST", -11*60*60),
		"UTC+05:45":   time.FixedZone("NPT", 5*60*60+45*60),
		"UTC+08 noon": time.FixedZone("CST", 8*60*60),
	}

	for name, zone := range zones {
		now := time.Now().In(zone)
		start, dates := trendWindow(now)

		if got, want := dates[len(dates)-1], now.UTC().Format("2006-01-02"); got != want {
			t.Errorf("%s: last date is %s, expected today's UTC date %s", name, got, want)
		}
		if got, want := dates[0], start.Format("2006-01-02"); got != want {
			t.Errorf("%s: first date %s does not match window start %s", name, got, want)
		}
	}
}

type fakeStatsRows struct {
	rows [][3]any
	i    int
	err  error
}

func (f *fakeStatsRows) Next() bool { return f.i < len(f.rows) }

func (f *fakeStatsRows) Scan(dest ...any) error {
	row := f.rows[f.i]
	f.i++
	*(dest[0].(*string)) = row[0].(string)
	*(dest[1].(*string)) = row[1].(string)
	*(dest[2].(*uint64)) = row[2].(uint64)
	return nil
}

func (f *fakeStatsRows) Err() error { return f.err }

func TestCollectLinkStatsDemultiplexesDimensions(t *testing.T) {
	rows := &fakeStatsRows{rows: [][3]any{
		{"browser", "Chrome", uint64(4)},
		{"trend", "2026-08-14", uint64(9)},
		{"total", "", uint64(120)},
		{"referrer", "example.com", uint64(3)},
		{"os", "macOS", uint64(6)},
		{"referrer", "news.ycombinator.com", uint64(11)},
		{"trend", "2026-08-13", uint64(2)},
		{"browser", "Firefox", uint64(7)},
		{"unknown-dimension", "ignored", uint64(99)},
	}}

	stats, err := collectLinkStats(rows)
	if err != nil {
		t.Fatalf("collectLinkStats returned an error: %v", err)
	}

	if stats.totalClicks != 120 {
		t.Errorf("Expected 120 total clicks, got %d", stats.totalClicks)
	}
	if stats.trend["2026-08-14"] != 9 || stats.trend["2026-08-13"] != 2 {
		t.Errorf("Unexpected trend map: %v", stats.trend)
	}
	if len(stats.oss) != 1 || stats.oss[0].Name != "macOS" || stats.oss[0].Value != 6 {
		t.Errorf("Unexpected OS distribution: %v", stats.oss)
	}

	if len(stats.referrers) != 2 || stats.referrers[0].Name != "news.ycombinator.com" {
		t.Errorf("Expected referrers sorted by value desc, got %v", stats.referrers)
	}
	if len(stats.browsers) != 2 || stats.browsers[0].Name != "Firefox" {
		t.Errorf("Expected browsers sorted by value desc, got %v", stats.browsers)
	}
}

func TestCollectLinkStatsReturnsEmptySlicesNotNil(t *testing.T) {
	stats, err := collectLinkStats(&fakeStatsRows{})
	if err != nil {
		t.Fatalf("collectLinkStats returned an error: %v", err)
	}

	if stats.referrers == nil || stats.browsers == nil || stats.oss == nil {
		t.Error("Expected empty slices rather than nil")
	}
	if stats.totalClicks != 0 {
		t.Errorf("Expected 0 total clicks, got %d", stats.totalClicks)
	}
}

func TestCollectLinkStatsPropagatesRowError(t *testing.T) {
	want := errors.New("clickhouse exploded")
	if _, err := collectLinkStats(&fakeStatsRows{err: want}); !errors.Is(err, want) {
		t.Errorf("Expected the row error to propagate, got %v", err)
	}
}
