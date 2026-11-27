-- +goose Up
-- A task integrator round records what it was, as its next rounds compare it: signature names the failing gate and how
-- it ended, or the failing captures, for a merged round whose checks failed, and the step's end kind, the refused
-- checks or that the step did not start, for a round that gave no verdict. It holds no free text, such as gate output,
-- step ids or the model's wording, so two rounds that failed the same way compare equal. A round recorded before this
-- migration has none.
ALTER TABLE integrate_rounds ADD COLUMN signature TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE integrate_rounds DROP COLUMN signature;
