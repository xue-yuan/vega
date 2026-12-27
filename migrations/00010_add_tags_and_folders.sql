-- +goose Up
-- Two independent ways to organise links, because they answer different
-- questions. A folder is exclusive ("which campaign owns this link"), so it is
-- a column on the link. Tags are cross-cutting ("everything paid, everything
-- social"), so they are a join table.
--
-- Names are unique per user case-insensitively: "Q3" and "q3" as separate tags
-- is a data-entry mistake, not a feature.

CREATE TABLE IF NOT EXISTS folders (
    id SERIAL PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name VARCHAR(60) NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_folders_user_name ON folders (user_id, lower(name));

CREATE TABLE IF NOT EXISTS tags (
    id SERIAL PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name VARCHAR(40) NOT NULL,
    color VARCHAR(20) NOT NULL DEFAULT 'emerald',
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_tags_user_name ON tags (user_id, lower(name));

CREATE TABLE IF NOT EXISTS link_tags (
    link_id INTEGER NOT NULL REFERENCES short_links(id) ON DELETE CASCADE,
    tag_id INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    PRIMARY KEY (link_id, tag_id)
);

-- The PK covers link -> tags; filtering the list by tag needs the reverse.
CREATE INDEX IF NOT EXISTS idx_link_tags_tag_id ON link_tags (tag_id);

-- Deleting a folder keeps its links and drops them back to "unfiled".
ALTER TABLE short_links ADD COLUMN folder_id INTEGER REFERENCES folders(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_short_links_folder_id ON short_links (folder_id);

-- +goose Down

DROP INDEX IF EXISTS idx_short_links_folder_id;
ALTER TABLE short_links DROP COLUMN IF EXISTS folder_id;
DROP INDEX IF EXISTS idx_link_tags_tag_id;
DROP TABLE IF EXISTS link_tags;
DROP INDEX IF EXISTS idx_tags_user_name;
DROP TABLE IF EXISTS tags;
DROP INDEX IF EXISTS idx_folders_user_name;
DROP TABLE IF EXISTS folders;
