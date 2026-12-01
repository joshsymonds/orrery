-- +goose Up
-- A task park's class, reason and the id of the trigger that woke the planner are kept on the task: park_class is the
-- class of the park, park its reason and park_wake the id of the trigger that woke the planner for it. They are '' for a
-- task that is not parked, and for every task written before this migration, which the default leaves as it was.
ALTER TABLE epic_tasks ADD COLUMN park_class TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_tasks ADD COLUMN park TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_tasks ADD COLUMN park_wake TEXT NOT NULL DEFAULT '';

-- +goose Down
-- The three columns go, with the parks they held. Nothing else reads them.
ALTER TABLE epic_tasks DROP COLUMN park_wake;
ALTER TABLE epic_tasks DROP COLUMN park;
ALTER TABLE epic_tasks DROP COLUMN park_class;
