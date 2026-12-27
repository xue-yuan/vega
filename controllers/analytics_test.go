package controllers

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestTrendWindowUsesUTCDates(t *testing.T) {
	taipei := time.FixedZone("CST", 8*60*60)

	start, dates := trendWindow(time.Date(2026, 8, 15, 7, 30, 0, 0, taipei), 7)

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
		start, dates := trendWindow(now, 7)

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
		{"window", "", uint64(18)},
		{"country", "TW", uint64(5)},
		{"device", "ios", uint64(8)},
		{"destination", "https://a.example", uint64(1)},
		{"destination", "https://b.example", uint64(12)},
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

	if stats.windowClicks != 18 {
		t.Errorf("Expected 18 window clicks, got %d", stats.windowClicks)
	}
	if len(stats.countries) != 1 || stats.countries[0].Name != "TW" {
		t.Errorf("Unexpected country distribution: %v", stats.countries)
	}
	if len(stats.devices) != 1 || stats.devices[0].Name != "ios" {
		t.Errorf("Unexpected device distribution: %v", stats.devices)
	}
	if len(stats.destinations) != 2 || stats.destinations[0].Name != "https://b.example" {
		t.Errorf("Expected destinations sorted by value desc, got %v", stats.destinations)
	}
}

func TestTrendWindowHonoursLongerRanges(t *testing.T) {
	for _, days := range []int{7, 30, 90} {
		start, dates := trendWindow(time.Date(2026, 8, 15, 7, 30, 0, 0, time.UTC), days)

		if len(dates) != days {
			t.Errorf("%d-day window produced %d dates", days, len(dates))
		}
		if got, want := dates[0], start.Format("2006-01-02"); got != want {
			t.Errorf("%d-day window: first date %s does not match start %s", days, got, want)
		}
		if got, want := dates[len(dates)-1], "2026-08-15"; got != want {
			t.Errorf("%d-day window: last date is %s, expected %s", days, got, want)
		}
	}
}

func TestCollectLinkStatsReturnsEmptySlicesNotNil(t *testing.T) {
	stats, err := collectLinkStats(&fakeStatsRows{})
	if err != nil {
		t.Fatalf("collectLinkStats returned an error: %v", err)
	}

	if stats.referrers == nil || stats.browsers == nil || stats.oss == nil ||
		stats.countries == nil || stats.devices == nil || stats.destinations == nil {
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

func TestLinkStatsQueryPerStore(t *testing.T) {
	since := time.Date(2026, 8, 8, 0, 0, 0, 0, time.UTC)

	chQuery, chArgs := linkStatsQuery("clickhouse", 7, since)
	pgQuery, pgArgs := linkStatsQuery("postgres", 7, since)

	if len(chArgs) != len(pgArgs) {
		t.Fatalf("Both stores should bind the same arguments, got %d and %d", len(chArgs), len(pgArgs))
	}
	if n := strings.Count(chQuery, "?"); n != len(chArgs) {
		t.Errorf("ClickHouse query has %d placeholders for %d arguments", n, len(chArgs))
	}

	if strings.Contains(pgQuery, "?") {
		t.Error("Postgres query still contains ? placeholders")
	}
	last := fmt.Sprintf("$%d", len(pgArgs))
	if !strings.Contains(pgQuery, last) || strings.Contains(pgQuery, fmt.Sprintf("$%d", len(pgArgs)+1)) {
		t.Errorf("Expected Postgres placeholders to run $1..%s", last)
	}

	if !strings.Contains(chQuery, "formatDateTime(") || strings.Contains(chQuery, "to_char(") {
		t.Error("ClickHouse query should bucket days with formatDateTime")
	}
	if !strings.Contains(pgQuery, "to_char(clicked_at AT TIME ZONE 'UTC'") || strings.Contains(pgQuery, "formatDateTime(") {
		t.Error("Postgres query should bucket days with to_char in UTC")
	}
}

func TestNumberPlaceholders(t *testing.T) {
	got := numberPlaceholders("a = ? AND b >= ? LIMIT ?")
	if want := "a = $1 AND b >= $2 LIMIT $3"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
