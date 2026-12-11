-- +goose Up
-- +goose StatementBegin
-- Add Prism reasoning effort columns to messages table. Set on Hyper turns
-- served through a Prism model, from the X-Prism-Model-Effort-* response
-- headers. They are only populated when the router reports an effort, so
-- they can be empty even when prism_model_id and prism_model_name are set.
ALTER TABLE messages ADD COLUMN prism_model_effort_id TEXT;
ALTER TABLE messages ADD COLUMN prism_model_effort_name TEXT;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- Remove Prism reasoning effort columns from messages table
ALTER TABLE messages DROP COLUMN prism_model_effort_id;
ALTER TABLE messages DROP COLUMN prism_model_effort_name;
-- +goose StatementEnd
