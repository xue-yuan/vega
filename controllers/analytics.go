package controllers

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"vega/config"
	"vega/models"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

type linkStats struct {
	totalClicks  int
	windowClicks int
	trend        map[string]int
	referrers    []models.DistributionData
	browsers     []models.DistributionData
	oss          []models.DistributionData
	countries    []models.DistributionData
	devices      []models.DistributionData
	destinations []models.DistributionData
	windowDays   int
}

const (
	dimTotal       = "total"
	dimWindow      = "window"
	dimTrend       = "trend"
	dimReferrer    = "referrer"
	dimBrowser     = "browser"
	dimOS          = "os"
	dimCountry     = "country"
	dimDevice      = "device"
	dimDestination = "destination"
)

// Analytics windows the dashboard is allowed to request. Anything else is
// rejected rather than clamped, so a typo shows up instead of silently
// returning a different range than the caller asked for.
var allowedWindowDays = map[int]bool{7: true, 30: true, 90: true}

const defaultWindowDays = 7

func newLinkStats() linkStats {
	return linkStats{
		trend:        map[string]int{},
		referrers:    []models.DistributionData{},
		browsers:     []models.DistributionData{},
		oss:          []models.DistributionData{},
		countries:    []models.DistributionData{},
		devices:      []models.DistributionData{},
		destinations: []models.DistributionData{},
	}
}

func queryLinkStats(ctx context.Context, linkID int32, since time.Time, days int) (linkStats, error) {
	stats := newLinkStats()

	if !config.AnalyticsEnabled() {
		return stats, nil
	}

	store := config.AnalyticsStore()
	query, args := linkStatsQuery(store, linkID, since)

	var rows statsRows
	if store == config.AnalyticsPostgres {
		pgRows, err := config.DB.Query(ctx, query, args...)
		if err != nil {
			return stats, err
		}
		defer pgRows.Close()
		rows = pgRows
	} else {
		chRows, err := config.CH.Query(ctx, query, args...)
		if err != nil {
			return stats, err
		}
		defer chRows.Close()
		rows = chRows
	}

	collected, err := collectLinkStats(rows)
	if err != nil {
		return collected, err
	}

	collected.windowDays = days
	return collected, nil
}

// linkStatsQuery builds the one round trip behind the analytics view for the
// given store. The SQL is shared; only the day bucketing and the placeholder
// syntax differ between ClickHouse and Postgres.
func linkStatsQuery(store string, linkID int32, since time.Time) (string, []any) {
	// Both bucket in UTC to match the date keys trendWindow generates.
	day := "formatDateTime(clicked_at, '%Y-%m-%d')"
	if store == config.AnalyticsPostgres {
		day = "to_char(clicked_at AT TIME ZONE 'UTC', 'YYYY-MM-DD')"
	}

	// Total is deliberately unfiltered (lifetime clicks) while everything else
	// is scoped to the window. Both are returned so the dashboard can label them
	// instead of showing a lifetime total next to windowed breakdowns that never
	// add up to it.
	parts := []string{
		`(SELECT 'total' AS dimension, '' AS name, count(*) AS value
		    FROM click_logs WHERE link_id = ?)`,
		`(SELECT 'window' AS dimension, '' AS name, count(*) AS value
		    FROM click_logs WHERE link_id = ? AND clicked_at >= ?)`,
		`(SELECT 'trend' AS dimension, ` + day + ` AS name, count(*) AS value
		    FROM click_logs WHERE link_id = ? AND clicked_at >= ?
		    GROUP BY name)`,
	}
	args := []any{linkID, linkID, since, linkID, since}

	// Dimension names and column names are compile-time constants, never input.
	for _, d := range []struct{ dimension, column string }{
		{dimReferrer, "referrer"},
		{dimBrowser, "browser"},
		{dimOS, "os"},
		{dimCountry, "country"},
		{dimDevice, "device"},
		{dimDestination, "destination"},
	} {
		parts = append(parts, fmt.Sprintf(
			`(SELECT '%s' AS dimension, %s AS name, count(*) AS value
			    FROM click_logs WHERE link_id = ? AND clicked_at >= ? AND %s != ''
			    GROUP BY name ORDER BY value DESC LIMIT %d)`,
			d.dimension, d.column, d.column, distributionLimit,
		))
		args = append(args, linkID, since)
	}

	query := strings.Join(parts, "\n UNION ALL\n")
	if store == config.AnalyticsPostgres {
		query = numberPlaceholders(query)
	}

	return query, args
}

// numberPlaceholders rewrites ClickHouse-style ? placeholders as Postgres $1,
// $2, ... in order. Only for queries built in this file, none of which contain
// a literal question mark.
func numberPlaceholders(query string) string {
	var b strings.Builder
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// distributionLimit caps each breakdown so a link with thousands of referrers
// still returns a bounded response.
const distributionLimit = 10

type statsRows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}

func collectLinkStats(rows statsRows) (linkStats, error) {
	stats := newLinkStats()

	for rows.Next() {
		var dimension, name string
		var value uint64
		if err := rows.Scan(&dimension, &name, &value); err != nil {
			return stats, err
		}

		switch dimension {
		case dimTotal:
			stats.totalClicks = int(value)
		case dimWindow:
			stats.windowClicks = int(value)
		case dimTrend:
			stats.trend[name] = int(value)
		case dimReferrer:
			stats.referrers = append(stats.referrers, models.DistributionData{Name: name, Value: int(value)})
		case dimBrowser:
			stats.browsers = append(stats.browsers, models.DistributionData{Name: name, Value: int(value)})
		case dimOS:
			stats.oss = append(stats.oss, models.DistributionData{Name: name, Value: int(value)})
		case dimCountry:
			stats.countries = append(stats.countries, models.DistributionData{Name: name, Value: int(value)})
		case dimDevice:
			stats.devices = append(stats.devices, models.DistributionData{Name: name, Value: int(value)})
		case dimDestination:
			stats.destinations = append(stats.destinations, models.DistributionData{Name: name, Value: int(value)})
		}
	}

	if err := rows.Err(); err != nil {
		return stats, err
	}

	// A UNION ALL gives no ordering guarantee across branches, so re-sort each
	// breakdown after splitting the rows apart.
	for _, d := range []*[]models.DistributionData{
		&stats.referrers, &stats.browsers, &stats.oss,
		&stats.countries, &stats.devices, &stats.destinations,
	} {
		sort.SliceStable(*d, func(i, j int) bool { return (*d)[i].Value > (*d)[j].Value })
	}

	return stats, nil
}

// trendWindow returns the inclusive start of a days-long window ending today,
// plus every date in it, so days with no clicks still render as zero.
func trendWindow(now time.Time, days int) (time.Time, []string) {
	utc := now.UTC()
	start := time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -(days - 1))

	dates := make([]string, days)
	for i := range dates {
		dates[i] = start.AddDate(0, 0, i).Format("2006-01-02")
	}

	return start, dates
}

func GetLinkAnalytics(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)
	linkIDStr := c.Params("id")

	linkID, err := strconv.Atoi(linkIDStr)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid Link ID"})
	}

	days := fiber.Query(c, "days", defaultWindowDays)
	if !allowedWindowDays[days] {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "days must be one of 7, 30 or 90"})
	}

	if resp := assertLinkOwnership(c, linkID, userID); resp != nil {
		return resp
	}

	trendStart, trendDates := trendWindow(time.Now(), days)

	stats, err := queryLinkStats(context.Background(), int32(linkID), trendStart, days)
	if err != nil {
		log.Printf("Failed to query analytics from %s: %v", config.AnalyticsStore(), err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Analytics database error"})
	}

	clicksTrend := make([]models.ClickTrendData, 0, len(trendDates))
	for _, date := range trendDates {
		clicksTrend = append(clicksTrend, models.ClickTrendData{
			Date:  date,
			Count: stats.trend[date],
		})
	}

	return c.JSON(models.LinkAnalyticsResponse{
		TotalClicks:  stats.totalClicks,
		WindowClicks: stats.windowClicks,
		WindowDays:   days,
		ClicksTrend:  clicksTrend,
		Referrers:    stats.referrers,
		Browsers:     stats.browsers,
		OSs:          stats.oss,
		Countries:    stats.countries,
		Devices:      stats.devices,
		Destinations: stats.destinations,
	})
}

// assertLinkOwnership returns a ready-to-send error response when the caller
// may not read the link's analytics, or nil when they may. Both the JSON and
// the CSV endpoint gate on it, so the two can never drift apart.
func assertLinkOwnership(c fiber.Ctx, linkID int, userID string) error {
	var dbUserID *string
	err := config.DB.QueryRow(
		context.Background(),
		"SELECT user_id FROM short_links WHERE id = $1",
		linkID,
	).Scan(&dbUserID)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Short link not found"})
		}
		log.Printf("Failed to look up link owner: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	if dbUserID == nil || *dbUserID != userID {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "You do not own this link"})
	}

	return nil
}

// maxExportRows bounds a CSV export. The dashboard charts are aggregates; this
// endpoint hands over the rows behind them, and a link with millions of clicks
// should return a large file rather than exhaust the server building a vast one.
const maxExportRows = 50000

var exportHeader = []string{"clicked_at", "browser", "os", "device", "country", "referrer", "destination", "rule"}

// ExportLinkAnalytics returns the raw click rows for a link as CSV, so the data
// can be taken into a spreadsheet or a warehouse instead of only being read off
// the dashboard.
func ExportLinkAnalytics(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)

	linkID, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid Link ID"})
	}

	days := fiber.Query(c, "days", defaultWindowDays)
	if !allowedWindowDays[days] {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "days must be one of 7, 30 or 90"})
	}

	if resp := assertLinkOwnership(c, linkID, userID); resp != nil {
		return resp
	}

	if !config.AnalyticsEnabled() {
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"error": "Analytics storage is unavailable, so there is nothing to export",
		})
	}

	var hash string
	if err := config.DB.QueryRow(context.Background(), "SELECT hash FROM short_links WHERE id = $1", linkID).Scan(&hash); err != nil {
		hash = strconv.Itoa(linkID)
	}

	since, _ := trendWindow(time.Now(), days)

	rows, closeRows, err := queryClickRows(context.Background(), int32(linkID), since)
	if err != nil {
		log.Printf("Failed to export click logs for link %d: %v", linkID, err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Analytics database error"})
	}
	defer closeRows()

	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	if err := writer.Write(exportHeader); err != nil {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to build the export"})
	}

	for rows.Next() {
		var clickedAt time.Time
		var browser, os, device, country, referrer, destination, rule string
		if err := rows.Scan(&clickedAt, &browser, &os, &device, &country, &referrer, &destination, &rule); err != nil {
			log.Printf("Failed to scan click row for export: %v", err)
			continue
		}

		if err := writer.Write([]string{
			clickedAt.UTC().Format(time.RFC3339),
			browser, os, device, country, referrer, destination, rule,
		}); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to build the export"})
		}
	}

	writer.Flush()
	if err := writer.Error(); err != nil {
		log.Printf("Failed to flush analytics export: %v", err)
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Failed to build the export"})
	}

	filename := fmt.Sprintf("vega-clicks-%s-%dd.csv", sanitizeFilenamePart(hash), days)
	c.Set("Content-Type", "text/csv; charset=utf-8")
	c.Set("Content-Disposition", `attachment; filename="`+filename+`"`)

	return c.Send(buf.Bytes())
}

const exportQuery = `SELECT clicked_at, browser, os, device, country, referrer, destination, rule
	   FROM click_logs
	  WHERE link_id = ? AND clicked_at >= ?
	  ORDER BY clicked_at DESC
	  LIMIT ?`

// queryClickRows returns the raw rows behind an export from whichever store is
// configured, plus the matching close function (the two drivers' Close
// signatures differ).
func queryClickRows(ctx context.Context, linkID int32, since time.Time) (statsRows, func(), error) {
	if config.AnalyticsStore() == config.AnalyticsPostgres {
		rows, err := config.DB.Query(ctx, numberPlaceholders(exportQuery), linkID, since, maxExportRows)
		if err != nil {
			return nil, nil, err
		}
		return rows, rows.Close, nil
	}

	rows, err := config.CH.Query(ctx, exportQuery, linkID, since, maxExportRows)
	if err != nil {
		return nil, nil, err
	}
	return rows, func() { _ = rows.Close() }, nil
}

// sanitizeFilenamePart keeps a user-controlled value from breaking out of the
// quoted filename in the Content-Disposition header.
func sanitizeFilenamePart(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	if b.Len() == 0 {
		return "link"
	}
	return b.String()
}
