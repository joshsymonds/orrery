-- +goose Up
-- The unix seconds a conversation started, and the summary stored for it. A session stored before this column was added
-- starts at the time of its first event, or 0 when it has none; its summary starts empty.
ALTER TABLE sessions ADD COLUMN started INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN conversation_summary TEXT NOT NULL DEFAULT '';
UPDATE sessions SET started = COALESCE((SELECT MIN(at) FROM events WHERE events.session_id = sessions.id), 0);

-- +goose Down
-- The start times and the summaries go.
ALTER TABLE sessions DROP COLUMN conversation_summary;
ALTER TABLE sessions DROP COLUMN started;
