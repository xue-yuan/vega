package controllers

import (
	"context"
	"errors"
	"log"
	"strconv"
	"time"

	"vega-backend/config"
	"vega-backend/models"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

func GetLinkAnalytics(c fiber.Ctx) error {
	userID := c.Locals("user_id").(string)
	linkIDStr := c.Params("id")

	linkID, err := strconv.Atoi(linkIDStr)
	if err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "Invalid Link ID"})
	}

	var dbUserID string
	err = config.DB.QueryRow(
		context.Background(),
		"SELECT user_id FROM short_links WHERE id = $1",
		linkID,
	).Scan(&dbUserID)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "Short link not found"})
		}
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Database error"})
	}

	if dbUserID != userID {
		return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "You do not own this link"})
	}

	var totalClicks int
	if config.CH != nil {
		err = config.CH.QueryRow(
			context.Background(),
			"SELECT count() FROM click_logs WHERE link_id = $1",
			linkID,
		).Scan(&totalClicks)
		if err != nil {
			log.Printf("Failed to count clicks from ClickHouse: %v", err)
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "Analytics database error"})
		}
	}

	clicksTrend := []models.ClickTrendData{}
	trendMap := make(map[string]int)
	now := time.Now()
	for i := 6; i >= 0; i-- {
		dateStr := now.AddDate(0, 0, -i).Format("2006-01-02")
		trendMap[dateStr] = 0
	}

	if config.CH != nil {
		rows, err := config.CH.Query(
			context.Background(),
			`SELECT formatDateTime(clicked_at, '%Y-%m-%d') AS date, count()
			 FROM click_logs
			 WHERE link_id = $1 AND clicked_at >= $2
			 GROUP BY date
			 ORDER BY date ASC`,
			linkID, now.AddDate(0, 0, -6).Truncate(24*time.Hour),
		)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var date string
				var count int
				if err := rows.Scan(&date, &count); err == nil {
					trendMap[date] = count
				}
			}
		} else {
			log.Printf("Failed to query click trends from ClickHouse: %v", err)
		}
	}

	for i := 6; i >= 0; i-- {
		dateStr := now.AddDate(0, 0, -i).Format("2006-01-02")
		clicksTrend = append(clicksTrend, models.ClickTrendData{
			Date:  dateStr,
			Count: trendMap[dateStr],
		})
	}

	referrers := []models.DistributionData{}
	if config.CH != nil {
		refRows, err := config.CH.Query(
			context.Background(),
			`SELECT referrer AS name, count() AS value
			 FROM click_logs
			 WHERE link_id = $1
			 GROUP BY referrer
			 ORDER BY value DESC
			 LIMIT 10`,
			linkID,
		)
		if err == nil {
			defer refRows.Close()
			for refRows.Next() {
				var d models.DistributionData
				if err := refRows.Scan(&d.Name, &d.Value); err == nil {
					referrers = append(referrers, d)
				}
			}
		} else {
			log.Printf("Failed to query referrers from ClickHouse: %v", err)
		}
	}

	browsers := []models.DistributionData{}
	if config.CH != nil {
		brRows, err := config.CH.Query(
			context.Background(),
			`SELECT browser AS name, count() AS value
			 FROM click_logs
			 WHERE link_id = $1
			 GROUP BY browser
			 ORDER BY value DESC`,
			linkID,
		)
		if err == nil {
			defer brRows.Close()
			for brRows.Next() {
				var d models.DistributionData
				if err := brRows.Scan(&d.Name, &d.Value); err == nil {
					browsers = append(browsers, d)
				}
			}
		} else {
			log.Printf("Failed to query browsers from ClickHouse: %v", err)
		}
	}

	oss := []models.DistributionData{}
	if config.CH != nil {
		osRows, err := config.CH.Query(
			context.Background(),
			`SELECT os AS name, count() AS value
			 FROM click_logs
			 WHERE link_id = $1
			 GROUP BY os
			 ORDER BY value DESC`,
			linkID,
		)
		if err == nil {
			defer osRows.Close()
			for osRows.Next() {
				var d models.DistributionData
				if err := osRows.Scan(&d.Name, &d.Value); err == nil {
					oss = append(oss, d)
				}
			}
		} else {
			log.Printf("Failed to query OS distribution from ClickHouse: %v", err)
		}
	}

	return c.JSON(models.LinkAnalyticsResponse{
		TotalClicks: totalClicks,
		ClicksTrend: clicksTrend,
		Referrers:   referrers,
		Browsers:    browsers,
		OSs:         oss,
	})
}
