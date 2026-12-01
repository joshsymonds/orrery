-- +goose Up
-- Whether an epic's reviewer is given the gate output its stage keeps: the reviewer's gate_output, read as 0 or 1. Every
-- reviewer stored before this column was added reads as not given it.
ALTER TABLE epic_reviewers ADD COLUMN gate_output INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE epic_reviewers DROP COLUMN gate_output;
