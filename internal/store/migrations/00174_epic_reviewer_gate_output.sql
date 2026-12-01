-- +goose Up
-- epic_reviewers.gate_output is 1 when the reviewer is given the gate output its stage keeps, and 0 otherwise. Every
-- row an existing store holds reads 0: no reviewer stored before this migration was given gate output.
ALTER TABLE epic_reviewers ADD COLUMN gate_output INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE epic_reviewers DROP COLUMN gate_output;
