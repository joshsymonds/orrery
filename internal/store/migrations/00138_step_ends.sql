-- +goose Up
-- Whether a step was started unjudged: its done return that passes its checks ends done with no judge call, since its
-- caller's own gates judge its work. A step stored before this column was added was judged, and reads back 0.
ALTER TABLE steps ADD COLUMN unjudged INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE steps DROP COLUMN unjudged;
