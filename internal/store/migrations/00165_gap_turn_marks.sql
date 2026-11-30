-- +goose Up
-- The epic's stall mark when each gap turn was given: tasks, runs and actions, the counts StallMark reads. A gap is given
-- a further planner turn only once the epic has moved since its last turn, so each turn row keeps the mark it was given
-- at. A row written before this migration holds zeros, which the mark of an epic with any task, run or action moves from.
ALTER TABLE epic_gap_turns ADD COLUMN tasks INTEGER NOT NULL DEFAULT 0;
ALTER TABLE epic_gap_turns ADD COLUMN runs INTEGER NOT NULL DEFAULT 0;
ALTER TABLE epic_gap_turns ADD COLUMN actions INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE epic_gap_turns DROP COLUMN actions;
ALTER TABLE epic_gap_turns DROP COLUMN runs;
ALTER TABLE epic_gap_turns DROP COLUMN tasks;
