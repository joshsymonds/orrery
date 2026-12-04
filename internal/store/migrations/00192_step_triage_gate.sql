-- +goose Up
-- Whether a writing step was started with its failed gates triaged: a failed gate's triage decides whether the run reruns
-- the gate or sends the step back for it. A step stored before this column was added was not triaged, and reads back 0.
ALTER TABLE steps ADD COLUMN triage_gate INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE steps DROP COLUMN triage_gate;
