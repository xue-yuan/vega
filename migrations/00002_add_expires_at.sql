-- +goose Up
-- SQL in this section is executed when the migration is applied.

ALTER TABLE short_links ADD COLUMN expires_at TIMESTAMP WITH TIME ZONE;

-- +goose Down
-- SQL in this section is executed when the migration is rolled back.

ALTER TABLE short_links DROP COLUMN expires_at;
