-- +goose Up
-- The caller's explicit effort, unknown for old requests and requests without a recognized level.
ALTER TABLE requests ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE requests DROP COLUMN reasoning_effort;
