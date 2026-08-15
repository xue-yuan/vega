-- +goose Up
-- Tracks uploaded images so they can be attributed to a user (for quota) and
-- swept up when nothing references them. Without this the uploads directory
-- grew forever and any user could fill the disk.

CREATE TABLE IF NOT EXISTS uploads (
    filename VARCHAR(255) PRIMARY KEY,
    user_id VARCHAR(255) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    size_bytes BIGINT NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_uploads_user_id ON uploads (user_id);
CREATE INDEX IF NOT EXISTS idx_uploads_created_at ON uploads (created_at);

-- +goose Down

DROP INDEX IF EXISTS idx_uploads_created_at;
DROP INDEX IF EXISTS idx_uploads_user_id;
DROP TABLE IF EXISTS uploads;
