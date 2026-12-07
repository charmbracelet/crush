-- +goose Up
CREATE TABLE worktrees (
    directory TEXT PRIMARY KEY,
    strategy TEXT NOT NULL DEFAULT 'git',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

-- +goose Down
DROP TABLE worktrees;
