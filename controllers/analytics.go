package controllers

import (
	"context"
	"errors"
	"log"
	"sort"
	"strconv"
	"time"

	"vega-backend/config"
	"vega-backend/models"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

type linkStats struct {
	totalClicks int
	trend       map[string]int
	referrers   []models.DistributionData
	browsers    []models.DistributionData
	oss         []models.DistributionData
}

const (
	dimTotal    = "total"
	dimTrend    = "trend"
	dimReferrer = "referrer"
	dimBrowser  = "browser"
	dimOS       = "os"
)

func queryLinkStats(ctx context.Context, linkID int32, since time.Time) (linkStats, error) {
	stats := linkStats{
		trend:     map[string]int{},
		referrers: []models.DistributionData{},
		browsers:  []models.DistributionData{},
		oss:       []models.DistributionData{},
	}

	if config.CH == nil {
		return stats, nil
	}

	rows, err := config.CH.Query(
		ctx,
		`(SELECT 'total' AS dimension, '' AS name, count() AS value
		    FROM click_logs WHERE link_id = ?)
		 UNION ALL
		 (SELECT 'trend' AS dimension, formatDateTime(clicked_at, '%Y-%m-%d') AS name, count() AS value
		    FROM click_logs WHERE link_id = ? AND clicked_at >= ?
		    GROUP BY name)
		 UNION ALL
		 (SELECT 'referrer' AS dimension, referrer AS name, count() AS value
		    FROM click_logs WHERE link_id = ? AND clicked_at >= ?
		    GROUP BY name ORDER BY value DESC LIMIT 10)
		 UNION ALL
		 (SELECT 'browser' AS dimension, browser AS name, count() AS value
		    FROM click_logs WHERE link_id = ? AND clicked_at >= ?
		    GROUP BY name ORDER BY value DESC LIMIT 10)
		 UNION ALL
		 (SELECT 'os' AS dimension, os AS name, count() AS value
		    FROM click_logs WHERE link_id = ? AND clicked_at >= ?
		    GROUP BY name ORDER BY value DESC LIMIT 10)`,
		linkID,
		linkID, since,
		linkID, since,
		linkID, since,
		linkID, since,
	)
	if err != nil {
		return stats, err
	}
	defer rows.Close()

	return collectLinkStats(rows)
}

type statsRows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}

func collectLinkStats(rows statsRows) (linkStats, error) {
	stats := linkStats{
		trend:     map[string]int{},
		referrers: []models.DistributionData{},
		browsers:  []models.DistributionData{},
		oss:       []models.DistributionData{},
	}

	for rows.Next() {
		var dimension, name string
		var value uint64
		if err := rows.Scan(&dimension, &name, &value); err != nil {
			return stats, err
		}

		switch dimension {
		case dimTotal:
			stats.totalClicks = int(value)
		case dimTrend:
			stats.trend[name] = int(value)
		case dimReferrer:
			stats.referrers = append(stats.referrers, models.DistributionData{Name: name, Value: int(value)})
		case dimBrowser:
			stats.browsers = append(stats.browsers, models.DistributionData{Name: name, Value: int(value)})
		case dimOS:
			stats.oss = append(stats.oss, models.DistributionData{Name: name, Value: int(value)})
		}
	}

	if err := rows.Err(); err != nil {
		return stats, err
	}

	for _, d := range []*[]models.DistributionData{&stats.referrers, &stats.browsers, &stats.oss} {
		sort.SliceStable(*d, func(i, j int) bool { return (*d)[i].Value > (*d)[j].Value })
	}

	return stats, nil
}

func trendWindow(now time.Time) (time.Time, []string) {
	utc := now.UTC()
	start := time.Date(utc.Year(), utc.Month(), utc.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -6)

	dates := make([]string, 7)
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

	var dbUserID *string
	err = config.DB.QueryRow(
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

	trendStart, trendDates := trendWindow(time.Now())

	stats, err := queryLinkStats(context.Background(), int32(linkID), trendStart)
	if err != nil {
		log.Printf("Failed to query analytics from ClickHouse: %v", err)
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
		TotalClicks: stats.totalClicks,
		ClicksTrend: clicksTrend,
		Referrers:   stats.referrers,
		Browsers:    stats.browsers,
		OSs:         stats.oss,
	})
}
