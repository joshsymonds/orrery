-- +goose Up
-- The tree and signature a failed try ended with, as its outcome records them: tree is the tree the try ran against and
-- signature is the signature of its failure. Both are '' for an outcome that records none, and for every outcome
-- written before this migration, which the default leaves as it was.
ALTER TABLE epic_task_rung_outcomes ADD COLUMN tree TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_task_rung_outcomes ADD COLUMN signature TEXT NOT NULL DEFAULT '';

-- +goose Down
-- The two columns go, with the tree and signature they held. Nothing else reads them.
ALTER TABLE epic_task_rung_outcomes DROP COLUMN signature;
ALTER TABLE epic_task_rung_outcomes DROP COLUMN tree;
