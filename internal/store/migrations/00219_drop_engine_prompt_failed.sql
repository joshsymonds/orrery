-- +goose Up
-- The prompt-failure marker is gone: a Say whose message is recorded succeeds, and a failed transmit after the record
-- fails the session with the message left owed, so no row of the table is written or read.
DROP TABLE engine_prompt_failed;

-- +goose Down
CREATE TABLE engine_prompt_failed (
    session_id TEXT NOT NULL,
    prompt_id TEXT NOT NULL,
    reason TEXT NOT NULL,
    PRIMARY KEY (session_id, prompt_id)
);
