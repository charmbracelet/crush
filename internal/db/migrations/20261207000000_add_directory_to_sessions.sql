-- +goose Up
ALTER TABLE sessions ADD COLUMN directory TEXT;

-- +goose Down
ALTER TABLE sessions DROP COLUMN directory;
