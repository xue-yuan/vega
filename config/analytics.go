package config

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
)

// Where click logs are written and read. ClickHouse is the default and the one
// to use at volume; Postgres lets a small deployment keep analytics without
// running a second database.
const (
	AnalyticsClickHouse = "clickhouse"
	AnalyticsPostgres   = "postgres"
)

// AnalyticsStore reports the configured click log store.
//
// The choice is explicit on purpose. Falling back to Postgres whenever
// ClickHouse happened to be unreachable at boot would quietly split one link's
// history across two databases, and neither would hold all of it.
func AnalyticsStore() string {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("ANALYTICS_STORE")), AnalyticsPostgres) {
		return AnalyticsPostgres
	}
	return AnalyticsClickHouse
}

// CheckAnalyticsStore rejects a value that names neither store, so a typo stops
// the server at startup instead of silently sending analytics to the default.
func CheckAnalyticsStore() error {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ANALYTICS_STORE"))) {
	case "", AnalyticsClickHouse, AnalyticsPostgres:
		return nil
	}
	return fmt.Errorf("ANALYTICS_STORE=%q: must be %q or %q", os.Getenv("ANALYTICS_STORE"), AnalyticsClickHouse, AnalyticsPostgres)
}

// AnalyticsEnabled reports whether the configured store is connected. When it
// is not, click logging is skipped and analytics read as empty rather than
// failing.
func AnalyticsEnabled() bool {
	if AnalyticsStore() == AnalyticsPostgres {
		return DB != nil
	}
	return CH != nil
}

const defaultRetentionDays = 365

// ClickLogRetentionDays bounds how long raw click rows are kept. The table is
// append-only and unbounded otherwise, and nothing in the product reads rows
// older than the analytics window.
func ClickLogRetentionDays() int {
	raw := os.Getenv("CLICK_LOG_RETENTION_DAYS")
	if raw == "" {
		return defaultRetentionDays
	}

	days, err := strconv.Atoi(raw)
	if err != nil || days <= 0 {
		log.Printf("Warning: invalid CLICK_LOG_RETENTION_DAYS=%q, using default %d", raw, defaultRetentionDays)
		return defaultRetentionDays
	}

	return days
}
