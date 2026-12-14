-- +goose Up
-- NULL means the observation itself is the latest update, including for legacy writers.
ALTER TABLE limit_readings ADD COLUMN updated_at INTEGER;

-- +goose Down
ALTER TABLE limit_readings DROP COLUMN updated_at;
