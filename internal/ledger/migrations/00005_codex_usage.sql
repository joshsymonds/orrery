-- +goose Up
-- A native app-server reading reports thread totals, not request totals. Its delta
-- is the request. Keep the original reading for the next delta and holder replay.
CREATE TABLE codex_usage (
    request_id INTEGER PRIMARY KEY REFERENCES requests(id),
    thread_id TEXT NOT NULL,
    turn_id TEXT NOT NULL,
    input_tokens INTEGER NOT NULL,
    cached_tokens INTEGER NOT NULL,
    output_tokens INTEGER NOT NULL,
    reasoning_tokens INTEGER NOT NULL
);
CREATE INDEX codex_usage_thread ON codex_usage (thread_id, request_id);

-- +goose Down
DROP TABLE codex_usage;
