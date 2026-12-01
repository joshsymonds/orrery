-- +goose Up
-- gate_output is 1 for a reviewer the epic gives the gate output its stage keeps, 0 for one it does not.
ALTER TABLE epic_reviewers ADD COLUMN gate_output INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE epic_reviewers DROP COLUMN gate_output;
