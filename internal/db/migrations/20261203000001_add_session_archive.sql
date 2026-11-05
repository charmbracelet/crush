-- +goose Up
ALTER TABLE sessions ADD COLUMN archived BOOLEAN NOT NULL DEFAULT 0;
CREATE INDEX idx_sessions_archive_updated ON sessions (archived, updated_at DESC)
WHERE parent_session_id IS NULL;

-- +goose Down
DROP INDEX idx_sessions_archive_updated;
ALTER TABLE sessions DROP COLUMN archived;
