-- +goose Up
-- Whether a step was started unjudged: its done return that passes its checks ends done with no judge call, since its
-- caller's own gates judge its work. A step stored before this column was added was judged, and reads back 0.
ALTER TABLE steps ADD COLUMN unjudged INTEGER NOT NULL DEFAULT 0;
-- The infrastructure fault a step that ended failed names: start, continue or grant, for what the engine knows kept the
-- step from its work, and '' for any other end, and for a step stored before this column was added.
ALTER TABLE steps ADD COLUMN fault TEXT NOT NULL DEFAULT '';
-- The infrastructure failure a task's build last reran its unit for, free, as a JSON object, and '' for none.
ALTER TABLE epic_tasks ADD COLUMN fault TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE epic_tasks DROP COLUMN fault;
ALTER TABLE steps DROP COLUMN fault;
ALTER TABLE steps DROP COLUMN unjudged;
