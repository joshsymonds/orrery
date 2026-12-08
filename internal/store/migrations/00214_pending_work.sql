-- +goose Up
-- The work a session waits on, as the engine records it: a row begins when the work starts, and ended is its end time,
-- 0 while it runs. event is the caller event that tells the session the work ended, marked under the session once it is
-- delivered. A session's rows are found by session, and a row's kind and work name it.
CREATE TABLE pending_work (
    session TEXT NOT NULL,
    kind TEXT NOT NULL,
    work TEXT NOT NULL,
    event TEXT NOT NULL,
    started INTEGER NOT NULL,
    ended INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (kind, work)
);
CREATE INDEX pending_work_session ON pending_work (session);

-- +goose Down
DROP TABLE pending_work;
