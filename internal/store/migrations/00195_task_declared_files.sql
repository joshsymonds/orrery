-- +goose Up
-- The files a task's implementers declared beyond its owned files, as a JSON array of objects with path and reason, one
-- per file in the order declared, and [] while none are declared. A declared file is one the task's work needs that its
-- Deliverable does not name, with the reason it needs it.
ALTER TABLE epic_tasks ADD COLUMN declared_files TEXT NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE epic_tasks DROP COLUMN declared_files;
