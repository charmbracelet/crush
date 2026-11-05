-- +goose Up
ALTER TABLE sessions ADD COLUMN last_activity_at INTEGER NOT NULL DEFAULT 0;

-- Activity and archive metadata must not reorder conversations by updated_at.
DROP TRIGGER update_sessions_updated_at;
-- +goose StatementBegin
CREATE TRIGGER update_sessions_updated_at
AFTER UPDATE OF title, message_count, prompt_tokens, completion_tokens, cost,
    summary_message_id, summary_cut_message_id, prev_summary_message_id,
    prev_summary_cut_message_id, todos, channel ON sessions
BEGIN
    UPDATE sessions SET updated_at = strftime('%s', 'now') WHERE id = new.id;
END;
-- +goose StatementEnd

-- Old databases have no run-end history. Include descendant conversations,
-- falling back to creation rather than renames or other metadata edits.
WITH RECURSIVE descendants(root_id, id) AS (
    SELECT id, id FROM sessions
    UNION
    SELECT d.root_id, s.id FROM descendants d
    JOIN sessions s ON s.parent_session_id = d.id
)
UPDATE sessions SET last_activity_at = max(created_at, coalesce((
    SELECT max(m.updated_at) FROM messages m
    JOIN descendants d ON d.id = m.session_id
    WHERE d.root_id = sessions.id
), created_at));

-- +goose Down
DROP TRIGGER update_sessions_updated_at;
-- +goose StatementBegin
CREATE TRIGGER update_sessions_updated_at AFTER UPDATE ON sessions
BEGIN
    UPDATE sessions SET updated_at = strftime('%s', 'now') WHERE id = new.id;
END;
-- +goose StatementEnd
ALTER TABLE sessions DROP COLUMN last_activity_at;
