-- +goose Up
-- SQL in this section is executed when the migration is applied.

ALTER TABLE short_links ADD COLUMN is_one_time BOOLEAN DEFAULT FALSE NOT NULL;
ALTER TABLE short_links ADD COLUMN is_active BOOLEAN DEFAULT TRUE NOT NULL;
ALTER TABLE short_links ADD COLUMN fallback_url VARCHAR(2048);

-- +goose Down
-- SQL in this section is executed when the migration is rolled back.

ALTER TABLE short_links DROP COLUMN is_one_time;
ALTER TABLE short_links DROP COLUMN is_active;
ALTER TABLE short_links DROP COLUMN fallback_url;
