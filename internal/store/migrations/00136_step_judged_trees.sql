-- +goose Up
-- A step's judge no longer sends a done return back once and ends the step at its second unmet verdict. It keeps the
-- trees of the done returns it found unmet, a JSON list, oldest first, and ends the step goal_unmet only when it finds
-- a return unmet on a tree it found unmet before; a read-only step's tree is empty, so its second unmet ends it. A row
-- stored before this migration reads with no tree, so its next unmet return is sent back.
ALTER TABLE steps DROP COLUMN loop_judge_sent;
ALTER TABLE steps ADD COLUMN loop_judged TEXT NOT NULL DEFAULT '[]';

-- +goose Down
-- The flag comes back as 00015_step_readopt.sql defined it, unset, since the Up dropped it.
ALTER TABLE steps DROP COLUMN loop_judged;
ALTER TABLE steps ADD COLUMN loop_judge_sent BOOLEAN NOT NULL DEFAULT 0;
