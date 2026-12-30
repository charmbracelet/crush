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
    created_at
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
    strftime('%s', 'now')
) RETURNING *;

-- name: GetSessionByID :one
SELECT *
FROM sessions
WHERE id = ? LIMIT 1;

-- name: GetLastSession :one
SELECT *
FROM sessions
WHERE parent_session_id IS NULL
ORDER BY updated_at DESC
LIMIT 1;

-- name: ListSessions :many
SELECT *
FROM sessions
WHERE parent_session_id is NULL
ORDER BY updated_at DESC;

-- name: UpdateSession :one
-- title, channel and rolled_up_cost are deliberately not written here:
-- RenameSession, SetSessionChannel and MarkSessionCostRolledUp own them, so a
-- load-modify-Save cycle with a stale session cannot clobber a rename, the
-- channel the coordinator just set, or the record of what was already billed
-- to the parent.
UPDATE sessions
SET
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


-- name: SetSessionCheckpoint :one
-- Writes only what compaction owns, so a rename or a cost added while the
-- checkpoint was being written survives.
UPDATE sessions
SET
    summary_message_id = ?,
    summary_cut_message_id = ?,
    prev_summary_message_id = ?,
    prev_summary_cut_message_id = ?,
    prompt_tokens = ?,
    completion_tokens = ?
WHERE id = ?
RETURNING *;

-- name: SetSessionTodos :one
UPDATE sessions
SET todos = ?
WHERE id = ?
RETURNING *;

-- name: AddSessionCost :one
UPDATE sessions
SET cost = cost + ?
WHERE id = ?
RETURNING *;

-- name: MarkSessionCostRolledUp :one
-- Records that everything the session has cost so far is billed to its
-- parent. Together with the parent's AddSessionCost it moves the cost up
-- exactly once; see session.RollUpCost.
UPDATE sessions
SET rolled_up_cost = cost
WHERE id = ?
RETURNING *;

-- name: RenameSession :one
UPDATE sessions
SET
    title = ?
WHERE id = ?
RETURNING *;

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
