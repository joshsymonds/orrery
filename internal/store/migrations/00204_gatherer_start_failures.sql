-- +goose Up
-- The last failed start of each epic's evidence gatherer: when it failed and why. A row stands from a start that failed
-- until a gatherer of the epic starts, which deletes it, so a brief that waits from before the failure, while no gatherer
-- runs, is one the gatherers have failed to start for. The stall check reads it so.
CREATE TABLE evidence_gatherer_failures (
    epic TEXT PRIMARY KEY,
    at INTEGER NOT NULL,
    reason TEXT NOT NULL
);

-- +goose Down
DROP TABLE evidence_gatherer_failures;
