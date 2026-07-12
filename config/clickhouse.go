package config

import (
	"context"
	"log"
	"os"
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

	err = conn.Exec(context.Background(), `
		CREATE TABLE IF NOT EXISTS click_logs (
			link_id Int32,
			clicked_at DateTime64(3, 'UTC'),
			browser String,
			os String,
			referrer String
		) ENGINE = MergeTree()
		ORDER BY (link_id, clicked_at)
	`)
	if err != nil {
		log.Printf("Warning: Failed to auto-create ClickHouse schema: %v. Analytics features might fail.", err)
		return nil
	}

	log.Println("ClickHouse analytics database connection established successfully")
	CH = conn
	return conn
}
