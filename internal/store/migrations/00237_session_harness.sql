-- +goose Up
-- The session owns its launch identity. A blank harness means a Claude session from before harness selection.
ALTER TABLE sessions ADD COLUMN harness TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN effort TEXT NOT NULL DEFAULT '';
-- Keep native thread ids out of Claude session lookups for message routing and transcript reads.
ALTER TABLE sessions ADD COLUMN native_thread TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_reviewers ADD COLUMN harness TEXT NOT NULL DEFAULT '';

-- Only accounting joins use a common key. Match the expression index to the view so batch lookups search by key.
CREATE VIEW session_usage_keys AS
SELECT id, kind, CAST(COALESCE(NULLIF(native_thread, ''), claude_session) AS TEXT) AS usage_key
FROM sessions;
CREATE INDEX sessions_usage_key ON sessions (CAST(COALESCE(NULLIF(native_thread, ''), claude_session) AS TEXT));

-- Read the same model after a switch, without duplicating it on steps. A step can exist without a session.
CREATE VIEW step_details AS
SELECT steps.*,
       CAST(COALESCE(sessions.harness, '') AS TEXT) AS harness,
       CAST(COALESCE(sessions.model, '') AS TEXT) AS model
FROM steps LEFT JOIN sessions ON sessions.id = steps.id AND sessions.kind = 'step';

CREATE VIEW step_session_listings AS
SELECT step_listings.*,
       CAST(COALESCE(sessions.harness, '') AS TEXT) AS harness,
       CAST(COALESCE(sessions.model, '') AS TEXT) AS model
FROM step_listings LEFT JOIN sessions ON sessions.id = step_listings.id AND sessions.kind = 'step';

-- +goose Down
DROP VIEW step_session_listings;
DROP VIEW step_details;
DROP INDEX sessions_usage_key;
DROP VIEW session_usage_keys;
ALTER TABLE epic_reviewers DROP COLUMN harness;
ALTER TABLE sessions DROP COLUMN native_thread;
ALTER TABLE sessions DROP COLUMN effort;
ALTER TABLE sessions DROP COLUMN model;
ALTER TABLE sessions DROP COLUMN harness;
