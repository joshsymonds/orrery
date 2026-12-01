-- +goose Up
-- The failure a try ended with, as its outcome records it: moved_by is the kind of failure, and gate, assertion and step
-- are the review gate, the claim of the finding and the step the failure came from. The next try starts from them, so
-- they are '' for an outcome that records none, and for every outcome written before this migration, which the default
-- leaves as it was.
ALTER TABLE epic_task_rung_outcomes ADD COLUMN moved_by TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_task_rung_outcomes ADD COLUMN gate TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_task_rung_outcomes ADD COLUMN assertion TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_task_rung_outcomes ADD COLUMN step TEXT NOT NULL DEFAULT '';

-- +goose Down
-- The four columns go, with the failures they held. Nothing else reads them.
ALTER TABLE epic_task_rung_outcomes DROP COLUMN step;
ALTER TABLE epic_task_rung_outcomes DROP COLUMN assertion;
ALTER TABLE epic_task_rung_outcomes DROP COLUMN gate;
ALTER TABLE epic_task_rung_outcomes DROP COLUMN moved_by;
