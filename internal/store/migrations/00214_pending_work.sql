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

-- The evidence captures the asking step has not been told the end of are pending work of that step, begun at each
-- capture's creation. A capture that has ended with its briefs settled ends here at its end. One still running, or
-- ended with its briefs not yet settled, is recorded as running, so a restart settles it and records its end.
INSERT INTO pending_work (session, kind, work, event, started, ended)
SELECT step, 'capture', id, 'capture:' || id, created, CASE WHEN ended != 0 AND settled = 1 THEN ended ELSE 0 END
FROM evidence_captures WHERE delivered = 0;

-- +goose Down
DROP TABLE pending_work;
