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

-- Each capture's pending work is its record now: the readers of the captures in flight read it there, so the column goes.
ALTER TABLE evidence_captures DROP COLUMN delivered;

-- A step with a caller that has a sessions row is work the caller waits on, so the steps in flight when this migration
-- runs get a row each, in the same form a step's start writes. ended is the step's end time once it has ended, and 0
-- while it runs. A step whose end its caller already has (a caller_events mark of its step event under the caller) gets
-- none.
INSERT INTO pending_work (session, kind, work, event, started, ended)
SELECT steps.caller, 'step', steps.id, 'step:' || steps.id, steps.started,
       CASE WHEN steps.end_value <> '' THEN steps.ended ELSE 0 END
FROM steps
WHERE steps.caller <> ''
  AND EXISTS (SELECT 1 FROM sessions WHERE sessions.id = steps.caller)
  AND NOT EXISTS (
      SELECT 1 FROM caller_events
      WHERE caller_events.event = 'step:' || steps.id AND caller_events.session = steps.caller
  );

-- +goose Down
-- The column comes back from the pending work and its marks: a capture is owed, and so not delivered, when its pending
-- work is recorded and no caller_events mark of its event under its session is; every other capture was delivered.
ALTER TABLE evidence_captures ADD COLUMN delivered INTEGER NOT NULL DEFAULT 0;
UPDATE evidence_captures SET delivered = 1
WHERE NOT EXISTS (
    SELECT 1 FROM pending_work AS w
    WHERE w.kind = 'capture' AND w.work = evidence_captures.id
      AND NOT EXISTS (SELECT 1 FROM caller_events AS e WHERE e.event = w.event AND e.session = w.session)
);
DROP TABLE pending_work;
