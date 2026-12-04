-- +goose Up
-- Whether a writing step is asked the triage of each failed gate of its done returns before its round is sent back: a
-- triage that rules a failure environment or flake reruns the gate in the round, and one that rules it a change sends the
-- round back with its reason. A step stored before this column was added is not asked, and reads back 0.
ALTER TABLE steps ADD COLUMN triage_gate INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE steps DROP COLUMN triage_gate;
