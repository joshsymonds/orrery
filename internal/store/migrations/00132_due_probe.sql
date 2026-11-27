-- +goose Up
-- A usage limit with no known reset stores a due row too, so it no longer waits on a command. Such a row is a probe row:
-- probe is 1, resets is 0, since is the unix second the limit was stored, and attempt counts the probe rows its target
-- has had, this one included. The due pass resumes a probe row once a limit reading of the target's account, observed
-- after since, shows the account usable, and otherwise after the backoff its attempt gives. A row stored before this
-- migration is a row for a known reset: probe 0, since 0 and attempt 0.
ALTER TABLE due_resumes ADD COLUMN probe INTEGER NOT NULL DEFAULT 0 CHECK (probe IN (0, 1));
ALTER TABLE due_resumes ADD COLUMN since INTEGER NOT NULL DEFAULT 0;
ALTER TABLE due_resumes ADD COLUMN attempt INTEGER NOT NULL DEFAULT 0;

-- A step that a limit with no known reset holds now, open and with no due row, gets its probe row, so the due pass
-- resumes it. Its id hashes nothing, since no write derives it again: it is the step id prefixed with probe:.
INSERT INTO due_resumes (id, kind, target, resets, state, probe, since, attempt)
SELECT 'probe:step:' || steps.id, 'step', steps.id, 0, 'due', 1, CAST(strftime('%s', 'now') AS INTEGER), 1
FROM steps
WHERE steps.end_value = '' AND steps.loop_limited = 1 AND steps.loop_limit_resets = 0
  AND NOT EXISTS (
      SELECT 1 FROM due_resumes WHERE due_resumes.kind = 'step' AND due_resumes.target = steps.id
        AND due_resumes.state = 'due'
  );

-- So does an epic that a planner turn's limit paused with no due row.
INSERT INTO due_resumes (id, kind, target, resets, state, probe, since, attempt)
SELECT 'probe:epic:' || epics.id, 'epic', epics.id, 0, 'due', 1, CAST(strftime('%s', 'now') AS INTEGER), 1
FROM epics
WHERE epics.paused = 1 AND epics.pause_source = 'limit'
  AND NOT EXISTS (
      SELECT 1 FROM due_resumes WHERE due_resumes.kind = 'epic' AND due_resumes.target = epics.id
        AND due_resumes.state = 'due'
  );

-- +goose Down
-- A probe row has no reset to wait for at the version before, so the Down deletes the probe rows, and the limits they
-- would resume wait on a command again.
DELETE FROM due_resumes WHERE probe = 1;
ALTER TABLE due_resumes DROP COLUMN attempt;
ALTER TABLE due_resumes DROP COLUMN since;
ALTER TABLE due_resumes DROP COLUMN probe;
