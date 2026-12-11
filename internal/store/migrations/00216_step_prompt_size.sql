-- +goose Up
-- The role a step's prompt was built for, the bytes of the prompt Claude was sent, and the sections of the prompt that
-- were largest, as a JSON list of {name, bytes}. A step stored before these columns were added reads back '' for the
-- role, 0 for the bytes and '[]' for the sections, which is no sections.
ALTER TABLE steps ADD COLUMN role TEXT NOT NULL DEFAULT '';
ALTER TABLE steps ADD COLUMN prompt_bytes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE steps ADD COLUMN prompt_sections TEXT NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE steps DROP COLUMN prompt_sections;
ALTER TABLE steps DROP COLUMN prompt_bytes;
ALTER TABLE steps DROP COLUMN role;
