-- +goose Up
-- How much of a subagent session's cost its parent has been charged. NULL
-- means a Crush that does not know this column made the session. That Crush
-- charges the parent itself, so the cost so far must not be charged again.
-- The updated_at trigger leaves this column out on purpose: recording a
-- charge must not make a session look recent.
ALTER TABLE sessions ADD COLUMN rolled_up_cost REAL CHECK (rolled_up_cost >= 0.0);

-- +goose Down
ALTER TABLE sessions DROP COLUMN rolled_up_cost;
