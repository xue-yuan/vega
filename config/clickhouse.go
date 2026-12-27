package config

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

var CH driver.Conn

func InitClickHouse() driver.Conn {
	host := os.Getenv("CLICKHOUSE_HOST")
	if host == "" {
		host = "localhost:9000"
	}
	dbName := os.Getenv("CLICKHOUSE_DB")
	if dbName == "" {
		dbName = "default"
	}
	user := os.Getenv("CLICKHOUSE_USER")
	if user == "" {
		user = "default"
	}
	password := os.Getenv("CLICKHOUSE_PASSWORD")

	opt := &clickhouse.Options{
		Addr: []string{host},
		Auth: clickhouse.Auth{
			Database: dbName,
			Username: user,
			Password: password,
		},
		Settings: clickhouse.Settings{
			"max_execution_time": 60,
		},
		DialTimeout: 5 * time.Second,
		Compression: &clickhouse.Compression{
			Method: clickhouse.CompressionLZ4,
		},
	}

	conn, err := clickhouse.Open(opt)
	if err != nil {
		log.Printf("Warning: Failed to open ClickHouse connection: %v. Analytics will run in fallback/degraded mode.", err)
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := conn.Ping(ctx); err != nil {
		log.Printf("Warning: ClickHouse ping failed: %v. Analytics will run in fallback/degraded mode.", err)
		return nil
	}

	if err := ensureClickLogSchema(context.Background(), conn); err != nil {
		log.Printf("Warning: Failed to auto-create ClickHouse schema: %v. Analytics features might fail.", err)
		return nil
	}

	log.Println("ClickHouse analytics database connection established successfully")
	CH = conn
	return conn
}

const defaultRetentionDays = 365

// clickLogRetentionDays bounds how long raw click rows are kept. The table is
// append-only and unbounded otherwise, and nothing in the product reads rows
// older than the analytics window.
func clickLogRetentionDays() int {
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

func ensureClickLogSchema(ctx context.Context, conn driver.Conn) error {
	retention := clickLogRetentionDays()

	// Partitioning by month keeps the per-link DELETE mutations issued when a
	// link is removed from rewriting the whole table, and lets TTL drop whole
	// parts instead of merging them away row by row.
	create := fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS click_logs (
			link_id Int32,
			clicked_at DateTime64(3, 'UTC'),
			browser String,
			os String,
			referrer String,
			destination String,
			rule LowCardinality(String),
			device LowCardinality(String),
			country LowCardinality(String)
		) ENGINE = MergeTree()
		PARTITION BY toYYYYMM(clicked_at)
		ORDER BY (link_id, clicked_at)
		TTL toDateTime(clicked_at) + INTERVAL %d DAY DELETE
	`, retention)

	if err := conn.Exec(ctx, create); err != nil {
		return err
	}

	// Tables created before attribution existed only have the original five
	// columns. ADD COLUMN IF NOT EXISTS is a metadata-only change, so this is
	// cheap on every boot and a no-op once applied.
	//
	// PARTITION BY cannot be altered onto an existing table — pre-existing
	// deployments stay unpartitioned until the table is rebuilt manually. TTL
	// does apply retroactively.
	alters := []string{
		"ALTER TABLE click_logs ADD COLUMN IF NOT EXISTS destination String",
		"ALTER TABLE click_logs ADD COLUMN IF NOT EXISTS rule LowCardinality(String)",
		"ALTER TABLE click_logs ADD COLUMN IF NOT EXISTS device LowCardinality(String)",
		"ALTER TABLE click_logs ADD COLUMN IF NOT EXISTS country LowCardinality(String)",
		fmt.Sprintf("ALTER TABLE click_logs MODIFY TTL toDateTime(clicked_at) + INTERVAL %d DAY DELETE", retention),
	}

	for _, stmt := range alters {
		if err := conn.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("%s: %w", stmt, err)
		}
	}

	return nil
}
