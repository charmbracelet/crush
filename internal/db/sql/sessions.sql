-- name: CreateSession :one
INSERT INTO sessions (
    id,
    parent_session_id,
    title,
    message_count,
    prompt_tokens,
    completion_tokens,
    cost,
    summary_message_id,
    updated_at,
    created_at,
    last_activity_at
) VALUES (
    ?,
    ?,
    ?,
    ?,
    ?,
    ?,
    ?,
    null,
    strftime('%s', 'now'),
    strftime('%s', 'now'),
    strftime('%s', 'now')
) RETURNING *;

-- name: GetSessionByID :one
SELECT *
FROM sessions
WHERE id = ? LIMIT 1;

-- name: GetLastSession :one
SELECT *
FROM sessions
WHERE parent_session_id IS NULL AND archived = 0
ORDER BY updated_at DESC
LIMIT 1;

-- name: ListSessions :many
SELECT *
FROM sessions
WHERE parent_session_id IS NULL AND archived = 0
ORDER BY updated_at DESC;

-- name: ListArchivedSessions :many
SELECT * FROM sessions
WHERE parent_session_id IS NULL AND archived = 1
ORDER BY updated_at DESC;

-- name: SetSessionArchived :one
UPDATE sessions SET archived = ?
WHERE id = ? AND parent_session_id IS NULL
RETURNING *;

-- name: UpdateSession :one
-- channel is deliberately not written here: SetSessionChannel owns the
-- binding, so a load-modify-Save cycle with a stale session cannot
-- clobber the channel the coordinator just set.
UPDATE sessions
SET
    title = ?,
    prompt_tokens = ?,
    completion_tokens = ?,
    summary_message_id = ?,
    summary_cut_message_id = ?,
    prev_summary_message_id = ?,
    prev_summary_cut_message_id = ?,
    cost = ?,
    todos = ?
WHERE id = ?
RETURNING *;

-- name: SetSessionChannel :one
UPDATE sessions
SET channel = ?
WHERE id = ?
RETURNING *;

-- name: UpdateSessionTitleAndUsage :exec
UPDATE sessions
SET
    title = ?,
    prompt_tokens = prompt_tokens + ?,
    completion_tokens = completion_tokens + ?,
    cost = cost + ?,
    updated_at = strftime('%s', 'now')
WHERE id = ?;


-- name: RenameSession :execrows
UPDATE sessions
SET
    title = ?
WHERE id = ?;

-- name: DeleteSession :exec
DELETE FROM sessions
WHERE id = ?;

-- name: ListDescendantSessionIDs :many
-- Returns the IDs of every session below the given one (sub-agent and
-- title sessions, and their own children), excluding the session itself.
WITH RECURSIVE descendants(id) AS (
    SELECT s.id
    FROM sessions s
    WHERE s.parent_session_id = ?
    UNION
    SELECT c.id
    FROM sessions c
    INNER JOIN descendants d ON c.parent_session_id = d.id
)
SELECT id FROM descendants;

-- name: RecordSessionActivity :exec
UPDATE sessions SET last_activity_at = sqlc.arg(last_activity_at)
WHERE id = sqlc.arg(id)
    AND last_activity_at < sqlc.arg(last_activity_at);
