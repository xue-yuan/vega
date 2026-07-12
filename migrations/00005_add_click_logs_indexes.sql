-- +goose Up
-- SQL in this section is executed when the migration is applied.

CREATE INDEX IF NOT EXISTS idx_click_logs_link_id_clicked_at 
ON click_logs (link_id, clicked_at);

-- +goose Down
-- SQL in this section is executed when the migration is rolled back.

DROP INDEX IF EXISTS idx_click_logs_link_id_clicked_at;
