-- +goose Up
-- A question's options with their descriptions, why its recommendation is recommended, the contract rows it concerns,
-- and where its answer was given. choices is a JSON array of {label, description} and concerns a JSON array of
-- {contract, row}. A question stored before this migration reads the empty values: no choices, no reason, no concerns
-- and no place.
ALTER TABLE design_questions ADD COLUMN choices TEXT NOT NULL DEFAULT '[]';
ALTER TABLE design_questions ADD COLUMN reason TEXT NOT NULL DEFAULT '';
ALTER TABLE design_questions ADD COLUMN concerns TEXT NOT NULL DEFAULT '[]';
ALTER TABLE design_questions ADD COLUMN place TEXT NOT NULL DEFAULT '' CHECK (place IN ('', 'design', 'contract', 'phone'));
-- The place the owner gave a log line's words in: design, contract or phone. A line stored before this migration, and a
-- line no owner's words were given at, read ''.
ALTER TABLE design_log ADD COLUMN place TEXT NOT NULL DEFAULT '' CHECK (place IN ('', 'design', 'contract', 'phone'));

-- +goose Down
-- The choices, reasons, concerns and places of questions, and the places of log lines, go.
ALTER TABLE design_log DROP COLUMN place;
ALTER TABLE design_questions DROP COLUMN place;
ALTER TABLE design_questions DROP COLUMN concerns;
ALTER TABLE design_questions DROP COLUMN reason;
ALTER TABLE design_questions DROP COLUMN choices;
