package config

import (
	"context"
	"database/sql"
	"log"
	"os"
	"strconv"
	"time"

	"vega/migrations"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

var DB *pgxpool.Pool

// envInt32 reads a non-negative integer setting, falling back on anything
// missing or malformed so a typo degrades to the default instead of failing.
func envInt32(key string, fallback int32) int32 {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}

	value, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || value < 0 {
		log.Printf("Warning: invalid %s=%q, using default %d", key, raw, fallback)
		return fallback
	}

	return int32(value)
}

func InitDB() *pgxpool.Pool {
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		databaseURL = "postgres://postgres:postgres@localhost:5432/short_url?sslmode=disable"
	}

	runMigrations(databaseURL)

	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		log.Fatalf("Unable to parse database URL: %v", err)
	}

	// A long-running server keeps a few warm connections. A serverless host runs
	// many short-lived instances, where idle connections held by each one only
	// exhaust the database's connection limit; set DB_MIN_CONNS=0 there.
	config.MaxConns = envInt32("DB_MAX_CONNS", 25)
	config.MinConns = envInt32("DB_MIN_CONNS", 5)
	if config.MaxConns < 1 {
		config.MaxConns = 1
	}
	if config.MinConns > config.MaxConns {
		config.MinConns = config.MaxConns
	}
	config.MaxConnIdleTime = 15 * time.Minute

	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		log.Fatalf("Unable to connect to database: %v", err)
	}

	if err := pool.Ping(context.Background()); err != nil {
		log.Fatalf("Database ping failed: %v", err)
	}

	log.Println("Database connection established successfully")
	DB = pool
	return pool
}

func runMigrations(databaseURL string) {
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		log.Fatalf("Failed to open db for migration: %v", err)
	}
	defer db.Close()

	if err := goose.SetDialect("postgres"); err != nil {
		log.Fatalf("Goose failed to set dialect: %v", err)
	}

	goose.SetBaseFS(migrations.FS)

	log.Println("Running database migrations...")
	if err := goose.Up(db, "."); err != nil {
		log.Fatalf("Goose migration failed: %v", err)
	}
	log.Println("Database migrations completed successfully")
}
