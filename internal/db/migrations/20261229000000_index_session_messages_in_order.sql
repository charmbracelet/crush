-- +goose Up
-- Without created_at in the index, reading a session sorts its messages in
-- memory, contents included.
CREATE INDEX IF NOT EXISTS idx_messages_session_created_at ON messages (session_id, created_at);
DROP INDEX IF EXISTS idx_messages_session_id;

-- +goose Down
CREATE INDEX IF NOT EXISTS idx_messages_session_id ON messages (session_id);
DROP INDEX IF EXISTS idx_messages_session_created_at;
