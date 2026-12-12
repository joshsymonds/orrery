-- +goose Up
-- The proof being run (zero is the primary item) and the red and green run ids of each additional proof, in order.
-- Both move with the task's build so resuming a pass cannot skip a proof or reuse a sibling's result.
ALTER TABLE epic_tasks ADD COLUMN proof_pos INTEGER NOT NULL DEFAULT 0;
ALTER TABLE epic_tasks ADD COLUMN proof_runs TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE epic_tasks DROP COLUMN proof_runs;
ALTER TABLE epic_tasks DROP COLUMN proof_pos;
