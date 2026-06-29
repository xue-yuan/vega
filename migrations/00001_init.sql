-- +goose Up
-- SQL in this section is executed when the migration is applied.

CREATE TABLE IF NOT EXISTS users (
    id VARCHAR(255) PRIMARY KEY,
    email VARCHAR(255) UNIQUE NOT NULL,
    name VARCHAR(255) NOT NULL,
    route_id VARCHAR(50) UNIQUE,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS short_links (
    id SERIAL PRIMARY KEY,
    original_url TEXT NOT NULL,
    hash VARCHAR(255) NOT NULL,
    user_id VARCHAR(255) REFERENCES users(id) ON DELETE SET NULL,
    password_hash VARCHAR(255),
    og_title VARCHAR(255),
    og_description TEXT,
    og_image TEXT,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
);

-- Index for non-member links: hash must be unique when user_id is null
CREATE UNIQUE INDEX idx_short_links_non_member_hash 
ON short_links (hash) 
WHERE user_id IS NULL;

-- Index for member links: hash must be unique per user
CREATE UNIQUE INDEX idx_short_links_member_hash 
ON short_links (user_id, hash) 
WHERE user_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS click_logs (
    id SERIAL PRIMARY KEY,
    link_id INT REFERENCES short_links(id) ON DELETE CASCADE,
    clicked_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
    browser VARCHAR(100),
    os VARCHAR(100),
    referrer TEXT
);

-- +goose Down
-- SQL in this section is executed when the migration is rolled back.

DROP TABLE IF EXISTS click_logs;
DROP TABLE IF EXISTS short_links;
DROP TABLE IF EXISTS users;
