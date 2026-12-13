-- +goose Up
-- Optional destination readings, one per process occurrence (not per logical command).
CREATE TABLE process_execution (
    run INTEGER PRIMARY KEY REFERENCES process_runs(id) ON DELETE CASCADE,
    readings_pb BLOB NOT NULL
);

-- +goose Down
DROP TABLE process_execution;
