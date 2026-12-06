-- +goose Up
-- The watch evidence a step held by an escalation keeps, so a re-adopted step is still held and its evidence is still
-- what the monitor was asked. '' when the step is not held by an escalation, which a step stored before this column was
-- added reads back as.
ALTER TABLE steps ADD COLUMN loop_escalated TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE steps DROP COLUMN loop_escalated;
