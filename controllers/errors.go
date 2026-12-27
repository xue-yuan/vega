package controllers

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// Postgres error codes the write paths translate into HTTP status codes rather
// than reporting as a generic 500.
const uniqueViolation = "23505"

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == uniqueViolation
}
