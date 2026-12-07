-- name: ListWorktrees :many
SELECT *
FROM worktrees
ORDER BY created_at DESC, directory ASC;

-- name: GetWorktree :one
SELECT *
FROM worktrees
WHERE directory = ? LIMIT 1;

-- name: UpsertWorktree :one
INSERT INTO worktrees (
    directory,
    strategy,
    created_at,
    updated_at
) VALUES (
    ?,
    ?,
    strftime('%s', 'now'),
    strftime('%s', 'now')
)
ON CONFLICT(directory) DO UPDATE SET
    strategy = excluded.strategy,
    updated_at = strftime('%s', 'now')
RETURNING *;

-- name: DeleteWorktree :exec
DELETE FROM worktrees
WHERE directory = ?;
