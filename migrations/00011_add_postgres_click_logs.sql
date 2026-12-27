-- +goose Up
-- Click logs for deployments that set ANALYTICS_STORE=postgres, so a small
-- install keeps analytics without running ClickHouse. With the default
-- (ANALYTICS_STORE=clickhouse) nothing writes here and the table stays empty;
-- ClickHouse is then the only source of click data, as 00006 describes.
--
-- Columns mirror the ClickHouse table so the analytics queries are the same
-- shape against either store. Empty strings rather than NULLs, as there.
--
-- No surrogate key: rows are append-only, never addressed one by one, and on a
-- small free-tier database the extra index would cost more than it is worth.
CREATE TABLE IF NOT EXISTS click_logs (
    link_id INT NOT NULL REFERENCES short_links(id) ON DELETE CASCADE,
    clicked_at TIMESTAMP WITH TIME ZONE NOT NULL,
    browser TEXT NOT NULL DEFAULT '',
    os TEXT NOT NULL DEFAULT '',
    referrer TEXT NOT NULL DEFAULT '',
    destination TEXT NOT NULL DEFAULT '',
    rule TEXT NOT NULL DEFAULT '',
    device TEXT NOT NULL DEFAULT '',
    country TEXT NOT NULL DEFAULT ''
);

-- Every analytics query is one link over a time window.
CREATE INDEX IF NOT EXISTS idx_click_logs_link_id_clicked_at
ON click_logs (link_id, clicked_at);

-- The retention sweep deletes by age across all links. Rows arrive in time
-- order, so a BRIN index serves that range at a fraction of a B-tree's size.
CREATE INDEX IF NOT EXISTS idx_click_logs_clicked_at_brin
ON click_logs USING brin (clicked_at);

-- +goose Down

DROP INDEX IF EXISTS idx_click_logs_clicked_at_brin;
DROP INDEX IF EXISTS idx_click_logs_link_id_clicked_at;
DROP TABLE IF EXISTS click_logs;
