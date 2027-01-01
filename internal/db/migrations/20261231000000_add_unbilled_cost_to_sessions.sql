-- +goose Up
-- What a subagent session spent that its parent has not been charged for.
-- It holds what is owed, not what was billed, because an older Crush can
-- still run on this database: that one bills the parent itself and leaves
-- this column alone, so nothing it spends is charged again. The same goes
-- for every session from before the column. A top session has no parent, so
-- nothing reads its own. The updated_at trigger leaves the column out on
-- purpose: settling must not make a session look recent.
ALTER TABLE sessions ADD COLUMN unbilled_cost REAL NOT NULL DEFAULT 0.0;

-- Finds a session's subagents, which every prompt does to settle them.
CREATE INDEX IF NOT EXISTS idx_sessions_parent_session_id ON sessions (parent_session_id)
WHERE parent_session_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS idx_sessions_parent_session_id;
ALTER TABLE sessions DROP COLUMN unbilled_cost;
