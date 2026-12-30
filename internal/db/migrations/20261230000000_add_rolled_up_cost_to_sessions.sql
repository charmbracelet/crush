-- +goose Up
-- rolled_up_cost is how much of a sub-agent session's cost has been added to
-- its parent. Keeping it beside the cost lets a restart tell what the parent
-- was already billed for, instead of guessing from whether a report landed.
ALTER TABLE sessions ADD COLUMN rolled_up_cost REAL NOT NULL DEFAULT 0.0 CHECK (rolled_up_cost >= 0.0);

-- Sessions that predate the column were billed under the old rules, which
-- assumed the parent had been charged for everything a session had cost.
-- Treat them as fully rolled up so an upgrade never bills anything twice.
-- The updated_at trigger does not list this column, so this leaves every
-- session's updated_at, and with it the most recent session, untouched.
UPDATE sessions SET rolled_up_cost = cost;

-- +goose Down
ALTER TABLE sessions DROP COLUMN rolled_up_cost;
