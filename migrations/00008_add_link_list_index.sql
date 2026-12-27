-- +goose Up
-- The dashboard list is always scoped to one user and, by default, ordered by
-- creation date. Without this the query planner sorts the user's whole set on
-- every page request.
--
-- Only the default ordering is indexed. Sorting by hash or expiry is rare
-- enough that a sort over a single user's links is cheaper than carrying two
-- more indexes on the write path.

CREATE INDEX IF NOT EXISTS idx_short_links_user_created
ON short_links (user_id, created_at DESC, id DESC);

-- +goose Down

DROP INDEX IF EXISTS idx_short_links_user_created;
