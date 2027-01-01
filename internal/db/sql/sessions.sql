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
-- title and channel are deliberately not written here: RenameSession and
-- SetSessionChannel own them, so a load-modify-Save cycle with a stale
-- session cannot clobber a rename or the channel the coordinator just set.
-- cost is added to for the same reason: a subagent's may land meanwhile.
UPDATE sessions
SET
    prompt_tokens = sqlc.arg(prompt_tokens),
    completion_tokens = sqlc.arg(completion_tokens),
    summary_message_id = sqlc.arg(summary_message_id),
    summary_cut_message_id = sqlc.arg(summary_cut_message_id),
    prev_summary_message_id = sqlc.arg(prev_summary_message_id),
    prev_summary_cut_message_id = sqlc.arg(prev_summary_cut_message_id),
    cost = cost + sqlc.arg(added_cost),
    unbilled_cost = unbilled_cost + sqlc.arg(added_cost),
    todos = sqlc.arg(todos)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: SetSessionChannel :one
UPDATE sessions
SET channel = ?
WHERE id = ?
RETURNING *;

-- name: UpdateSessionTitleAndUsage :exec
UPDATE sessions
SET
    title = sqlc.arg(title),
    prompt_tokens = prompt_tokens + sqlc.arg(prompt_tokens),
    completion_tokens = completion_tokens + sqlc.arg(completion_tokens),
    cost = cost + sqlc.arg(cost),
    unbilled_cost = unbilled_cost + sqlc.arg(cost),
    updated_at = strftime('%s', 'now')
WHERE id = sqlc.arg(id);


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
SET
    cost = cost + sqlc.arg(cost),
    unbilled_cost = unbilled_cost + sqlc.arg(cost)
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: MarkSessionBilled :exec
UPDATE sessions
SET unbilled_cost = 0
WHERE id = ?;

-- name: ListSessionTreeUnbilled :many
-- Lists every session in the tree the given one belongs to, children ahead
-- of their parents. Nothing is listed when the top session is gone.
WITH RECURSIVE ancestors(id, parent_id) AS (
    SELECT s.id, s.parent_session_id
    FROM sessions s
    WHERE s.id = ?
    UNION
    SELECT p.id, p.parent_session_id
    FROM sessions p
    INNER JOIN ancestors a ON p.id = a.parent_id
),
tree(id, depth) AS (
    SELECT a.id, 0
    FROM ancestors a
    WHERE a.parent_id IS NULL
    UNION
    SELECT c.id, t.depth + 1
    FROM sessions c
    INNER JOIN tree t ON c.parent_session_id = t.id
)
SELECT s.id, s.parent_session_id, s.unbilled_cost
FROM tree t
INNER JOIN sessions s ON s.id = t.id
ORDER BY t.depth DESC;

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
