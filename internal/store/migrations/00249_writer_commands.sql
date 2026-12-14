-- +goose Up
ALTER TABLE command_runs ADD COLUMN source_stamp TEXT NOT NULL DEFAULT '';
CREATE INDEX command_runs_caller ON command_runs(caller, id);

-- +goose Down
DROP INDEX command_runs_caller;
ALTER TABLE command_runs DROP COLUMN source_stamp;
