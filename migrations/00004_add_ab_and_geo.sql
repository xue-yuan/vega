-- +goose Up
-- SQL in this section is executed when the migration is applied.

ALTER TABLE short_links ADD COLUMN is_ab_test BOOLEAN DEFAULT FALSE NOT NULL;
ALTER TABLE short_links ADD COLUMN ios_url VARCHAR(2048);
ALTER TABLE short_links ADD COLUMN android_url VARCHAR(2048);
ALTER TABLE short_links ADD COLUMN desktop_url VARCHAR(2048);
ALTER TABLE short_links ADD COLUMN is_geo_targeted BOOLEAN DEFAULT FALSE NOT NULL;

CREATE TABLE link_destinations (
    id SERIAL PRIMARY KEY,
    link_id INTEGER NOT NULL REFERENCES short_links(id) ON DELETE CASCADE,
    url VARCHAR(2048) NOT NULL,
    weight INTEGER NOT NULL DEFAULT 1,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP NOT NULL
);

CREATE TABLE link_geo_rules (
    id SERIAL PRIMARY KEY,
    link_id INTEGER NOT NULL REFERENCES short_links(id) ON DELETE CASCADE,
    country_code VARCHAR(2) NOT NULL,
    url VARCHAR(2048) NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP NOT NULL
);

-- +goose Down
-- SQL in this section is executed when the migration is rolled back.

DROP TABLE IF EXISTS link_geo_rules;
DROP TABLE IF EXISTS link_destinations;
ALTER TABLE short_links DROP COLUMN IF EXISTS is_geo_targeted;
ALTER TABLE short_links DROP COLUMN IF EXISTS desktop_url;
ALTER TABLE short_links DROP COLUMN IF EXISTS android_url;
ALTER TABLE short_links DROP COLUMN IF EXISTS ios_url;
ALTER TABLE short_links DROP COLUMN IF EXISTS is_ab_test;
