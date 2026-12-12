-- +goose Up
-- Original choices belong to the task. Recovery changes are applied by version, like the deliverable.
ALTER TABLE epic_tasks ADD COLUMN writer TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_tasks ADD COLUMN writer_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_tasks ADD COLUMN additional_evidence TEXT NOT NULL DEFAULT '[]';
ALTER TABLE epic_task_versions ADD COLUMN writer TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_task_versions ADD COLUMN writer_reason TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE epic_task_versions DROP COLUMN writer_reason;
ALTER TABLE epic_task_versions DROP COLUMN writer;
ALTER TABLE epic_tasks DROP COLUMN additional_evidence;
ALTER TABLE epic_tasks DROP COLUMN writer_reason;
ALTER TABLE epic_tasks DROP COLUMN writer;
