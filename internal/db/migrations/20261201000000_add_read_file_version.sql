-- +goose Up
ALTER TABLE read_files ADD COLUMN mtime_ns INTEGER;
ALTER TABLE read_files ADD COLUMN size_bytes INTEGER;

-- +goose Down
ALTER TABLE read_files DROP COLUMN size_bytes;
ALTER TABLE read_files DROP COLUMN mtime_ns;
