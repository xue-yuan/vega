-- +goose Up
-- Analytics moved to ClickHouse; nothing has written to this table since.
-- Leaving it in place invites the next reader to mistake it for the source of
-- truth, and its FK/CASCADE makes every link deletion touch a dead table.

DROP INDEX IF EXISTS idx_click_logs_link_id_clicked_at;
DROP TABLE IF EXISTS click_logs;

-- +goose Down
-- Recreates the empty table as it stood after 00005. The data is not
-- recoverable from here; it lives in ClickHouse.

CREATE TABLE IF NOT EXISTS click_logs (
    id SERIAL PRIMARY KEY,
    link_id INT REFERENCES short_links(id) ON DELETE CASCADE,
    clicked_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
    browser VARCHAR(100),
    os VARCHAR(100),
    referrer TEXT
);

CREATE INDEX IF NOT EXISTS idx_click_logs_link_id_clicked_at
ON click_logs (link_id, clicked_at);
