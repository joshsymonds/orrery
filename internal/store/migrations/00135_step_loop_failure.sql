-- +goose Up
-- A step's loop no longer counts the failing returns it sent back. It sends a failed round back until the round fails
-- as the round before it did, so it keeps the repeat key of the latest round it sent back in place of the count: a
-- SHA-256 over the lines that round's failed checks are compared by and, for a writing step, its HEAD. A row stored
-- before this migration reads with no key, so its next failed round is sent back.
ALTER TABLE steps DROP COLUMN loop_continues;
ALTER TABLE steps ADD COLUMN loop_failure TEXT NOT NULL DEFAULT '';

-- +goose Down
-- The count comes back as 00015_step_readopt.sql defined it, at 0, since the Up dropped it.
ALTER TABLE steps DROP COLUMN loop_failure;
ALTER TABLE steps ADD COLUMN loop_continues INTEGER NOT NULL DEFAULT 0;
