-- +goose Up
-- The slowdowns an epic's end-of-epic review stored at its freeze: one row per epic, the encoded list of the gate and test
-- slowdowns the review's cost reviewer was given, with the revision the review froze at. slowdowns is "" when the review
-- found none, and an epic with no row has none stored.
CREATE TABLE epic_review_slowdowns (
    epic TEXT PRIMARY KEY,
    revision TEXT NOT NULL,
    slowdowns TEXT NOT NULL
);

-- The index on repository and command key serves the history of one gate or check command: the runs of a command in a
-- repository, newest first by end, that the run-cost review reads at its freeze.
CREATE INDEX process_runs_repository_command_key ON process_runs (repository, command_key);

-- +goose Down
-- The index and the slowdowns table go, so the stored slowdowns and the command-key index are removed together.
DROP INDEX process_runs_repository_command_key;
DROP TABLE epic_review_slowdowns;
