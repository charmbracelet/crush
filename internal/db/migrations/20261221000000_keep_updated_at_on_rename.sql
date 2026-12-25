-- +goose Up
-- Renaming a session must not make it the most recent one, so the trigger
-- fires for every column except title. List new session columns here too.
-- +goose StatementBegin
DROP TRIGGER IF EXISTS update_sessions_updated_at;
CREATE TRIGGER update_sessions_updated_at
AFTER UPDATE OF
    parent_session_id, message_count, prompt_tokens, completion_tokens, cost,
    summary_message_id, summary_cut_message_id, prev_summary_message_id,
    prev_summary_cut_message_id, todos, channel
ON sessions
BEGIN
UPDATE sessions SET updated_at = strftime('%s', 'now')
WHERE id = new.id;
END;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER IF EXISTS update_sessions_updated_at;
CREATE TRIGGER update_sessions_updated_at
AFTER UPDATE ON sessions
BEGIN
UPDATE sessions SET updated_at = strftime('%s', 'now')
WHERE id = new.id;
END;
-- +goose StatementEnd
