-- +goose Up
-- epic_host_calls holds the host calls an epic's host work runs off the interpreter's pass, one row per call, numbered by
-- seq within its epic. call says what the call does, such as 'work integrate prepare' or 'stranded tasks'. key is the
-- identity of a read whose result is kept, and '' for work, which keeps no result. host is the host the call runs on.
-- started_at is when the call started and ended_at, NULL while it is under way, when it ended. outcome is '' while the
-- call is under way, then 'done' or 'failed', with detail its reason and result what a read returned.
CREATE TABLE epic_host_calls (
    epic TEXT NOT NULL,
    seq INTEGER NOT NULL,
    call TEXT NOT NULL,
    key TEXT NOT NULL DEFAULT '',
    host TEXT NOT NULL,
    started_at INTEGER NOT NULL,
    ended_at INTEGER,
    outcome TEXT NOT NULL DEFAULT '',
    detail TEXT NOT NULL DEFAULT '',
    result BLOB,
    PRIMARY KEY (epic, seq)
);

-- +goose Down
-- The table goes, with the calls it held. Nothing else reads it.
DROP TABLE epic_host_calls;
