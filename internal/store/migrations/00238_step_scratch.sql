-- +goose Up
-- A disposable checkout may be writable even when the step publishes no changes.
-- Never infer permission from a missing checkout fingerprint on an older row.
ALTER TABLE steps ADD COLUMN scratch BOOLEAN NOT NULL DEFAULT FALSE CHECK (NOT scratch OR read_only);


-- Refresh sqlc's expansion of steps.* after adding the column.
DROP VIEW step_details;
CREATE VIEW step_details AS
SELECT steps.*,
       CAST(COALESCE(sessions.harness, '') AS TEXT) AS harness,
       CAST(COALESCE(sessions.model, '') AS TEXT) AS model
FROM steps LEFT JOIN sessions ON sessions.id = steps.id AND sessions.kind = 'step';

-- +goose Down
ALTER TABLE steps DROP COLUMN scratch;
