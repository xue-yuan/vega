-- +goose Up
-- Custom domains let a paying user serve links from their own host
-- (https://go.acme.com/spring) instead of the shared /@route/hash shape.
--
-- A domain is inert until DNS proves ownership: the user points a TXT record at
-- the token below and calls the verify endpoint. Only verified domains resolve.

CREATE TABLE IF NOT EXISTS custom_domains (
    id SERIAL PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    domain VARCHAR(253) NOT NULL UNIQUE,
    verification_token VARCHAR(64) NOT NULL,
    verified_at TIMESTAMP WITH TIME ZONE,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_custom_domains_user_id ON custom_domains (user_id);

-- Dropping the domain keeps its links, which fall back to the owner's route ID.
ALTER TABLE short_links ADD COLUMN domain_id INTEGER REFERENCES custom_domains(id) ON DELETE SET NULL;

-- Hashes are scoped to whatever namespace serves them. A domain link lives under
-- its host, so it must not collide with the owner's /@route links -- otherwise
-- moving one link onto a domain would reserve that path in both places.
CREATE UNIQUE INDEX idx_short_links_domain_hash
ON short_links (domain_id, hash)
WHERE domain_id IS NOT NULL;

DROP INDEX IF EXISTS idx_short_links_member_hash;

CREATE UNIQUE INDEX idx_short_links_member_hash
ON short_links (user_id, hash)
WHERE user_id IS NOT NULL AND domain_id IS NULL;

-- +goose Down

DROP INDEX IF EXISTS idx_short_links_member_hash;

CREATE UNIQUE INDEX idx_short_links_member_hash
ON short_links (user_id, hash)
WHERE user_id IS NOT NULL;

DROP INDEX IF EXISTS idx_short_links_domain_hash;
ALTER TABLE short_links DROP COLUMN IF EXISTS domain_id;

DROP INDEX IF EXISTS idx_custom_domains_user_id;
DROP TABLE IF EXISTS custom_domains;
