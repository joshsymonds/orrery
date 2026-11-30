-- +goose Up
-- The idea a design was made from: what was asked, as the Director wrote it, and '' for a design created before this
-- column was added and for a design of one.
ALTER TABLE designs ADD COLUMN idea TEXT NOT NULL DEFAULT '';
-- The unix seconds of the owner's messages the idea came from, as a JSON array of integers, and '[]' for none.
ALTER TABLE designs ADD COLUMN idea_messages TEXT NOT NULL DEFAULT '[]';
-- The sessions row id of the session that wrote the idea, and '' for none.
ALTER TABLE designs ADD COLUMN idea_writer TEXT NOT NULL DEFAULT '';
-- When the idea was written, in unix seconds, and 0 for none.
ALTER TABLE designs ADD COLUMN idea_at INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE designs DROP COLUMN idea_at;
ALTER TABLE designs DROP COLUMN idea_writer;
ALTER TABLE designs DROP COLUMN idea_messages;
ALTER TABLE designs DROP COLUMN idea;
