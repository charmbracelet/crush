-- name: GetMessage :one
SELECT *
FROM messages
WHERE id = ? LIMIT 1;

-- name: ListMessagesBySession :many
SELECT *
FROM messages
WHERE session_id = ?
ORDER BY created_at ASC;

-- name: ListMessagesBySessionFromSummary :many
-- Messages from the summary onward, which is all a compacted session sends.
-- created_at has one-second resolution, so a few messages preceding the
-- summary can come back too; the caller slices from the summary by ID.
SELECT m.*
FROM messages m
WHERE m.session_id = ?
  AND m.created_at >= (SELECT s.created_at FROM messages s WHERE s.id = ?)
ORDER BY m.created_at ASC, m.rowid ASC;

-- name: CreateMessage :one
INSERT INTO messages (
    id,
    session_id,
    role,
    parts,
    model,
    model_name,
    provider,
    is_summary_message,
    created_at,
    updated_at
) VALUES (
    ?, ?, ?, ?, ?, ?, ?, ?, strftime('%s', 'now'), strftime('%s', 'now')
)
RETURNING *;

-- name: UpdateMessage :exec
UPDATE messages
SET
    parts = ?,
    model_name = ?,
    prism_model_id = ?,
    prism_model_name = ?,
    prism_model_effort_id = ?,
    prism_model_effort_name = ?,
    prism_hypercredit_savings = ?,
    prism_dollar_savings = ?,
    finished_at = ?,
    updated_at = strftime('%s', 'now')
WHERE id = ?;


-- name: DeleteMessage :exec
DELETE FROM messages
WHERE id = ?;

-- name: DeleteSessionMessages :exec
DELETE FROM messages
WHERE session_id = ?;

-- name: ListUserMessagesBySession :many
-- Backs prompt history, which steps back one entry at a time, so it skips
-- what the user did not type: reports, channel messages and hidden
-- continuations. The unary + keeps SQLite on the session index; see
-- GetLastAssistantMessageBySession.
SELECT *
FROM messages
WHERE session_id = ? AND +role = 'user'
  AND EXISTS (
    SELECT 1 FROM json_each(CASE WHEN json_valid(parts) THEN parts ELSE '[]' END)
    WHERE json_extract(value, '$.type') = 'shell_command'
       OR (json_extract(value, '$.type') = 'text'
           AND json_extract(value, '$.data.text') <> ''
           AND json_extract(value, '$.data.text') NOT LIKE '<channel%'
           AND NOT COALESCE(json_extract(value, '$.data.hidden'), 0))
  )
ORDER BY created_at DESC
LIMIT 200;

-- name: ListAllUserMessages :many
-- ListUserMessagesBySession for when no session is open. Needs
-- idx_messages_role_created_at to seek rather than scan the table.
-- Child sessions are excluded: a subagent's task prompt is a user
-- message too, but the user never typed it, so it has no place in the
-- prompt history.
SELECT m.*
FROM messages m
JOIN sessions s ON s.id = m.session_id
WHERE m.role = 'user' AND s.parent_session_id IS NULL
  AND EXISTS (
    SELECT 1 FROM json_each(CASE WHEN json_valid(m.parts) THEN m.parts ELSE '[]' END)
    WHERE json_extract(value, '$.type') = 'shell_command'
       OR (json_extract(value, '$.type') = 'text'
           AND json_extract(value, '$.data.text') <> ''
           AND json_extract(value, '$.data.text') NOT LIKE '<channel%'
           AND NOT COALESCE(json_extract(value, '$.data.hidden'), 0))
  )
ORDER BY m.created_at DESC
LIMIT 200;

-- name: GetLastAssistantMessageBySession :one
-- The unary + keeps SQLite off idx_messages_role_created_at, which would
-- walk every assistant message in the database to find this session's.
SELECT *
FROM messages
WHERE session_id = ? AND +role = 'assistant' AND is_summary_message = 0
ORDER BY created_at DESC
LIMIT 1;
