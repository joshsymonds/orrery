-- +goose Up
-- The finding a question was asked on, as the stage wrote it: what the question turns on, and '' for a question stored
-- before this column was added and for a question with none.
ALTER TABLE design_questions ADD COLUMN finding TEXT NOT NULL DEFAULT '';
-- The revision note a disposition carries: what the item now says, and '' for a disposition stored before this column was
-- added and for a disposition with none.
ALTER TABLE design_dispositions ADD COLUMN revised TEXT NOT NULL DEFAULT '';

-- +goose Down
-- The findings of questions and the revision notes of dispositions go.
ALTER TABLE design_dispositions DROP COLUMN revised;
ALTER TABLE design_questions DROP COLUMN finding;
