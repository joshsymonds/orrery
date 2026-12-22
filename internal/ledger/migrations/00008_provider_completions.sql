-- +goose Up
-- One Google turn or Muse model completion, even across holder replay.
CREATE TABLE provider_completions (
    request_id INTEGER PRIMARY KEY REFERENCES requests(id),
    provider TEXT NOT NULL,
    session_id TEXT NOT NULL,
    completion_id TEXT NOT NULL,
    reasoning_tokens INTEGER NOT NULL,
    UNIQUE(provider, session_id, completion_id)
);

-- +goose Down
DROP TABLE provider_completions;
