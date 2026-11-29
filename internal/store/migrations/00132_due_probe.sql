-- +goose Up
-- A usage limit with no known reset stores a due row too, so it no longer waits on a command. Such a row is a probe row:
-- probe is 1, resets is 0, since is the unix second the limit was stored, and attempt counts the probe rows its target
-- has had, this one included. The due pass resumes a probe row once a limit reading of the target's account, observed
-- after since, shows the account usable, and otherwise after the backoff its attempt gives. A row stored before this
-- migration is a row for a known reset: probe 0, since 0 and attempt 0.
--
-- blind is 1 once the due pass resumed the probe row with no reading showing its account usable, and account names the
-- account the pass read for it. stuck is 1 on a probe row whose target's previous probe row was resumed blind: the
-- resume met the limit again with nothing showing the account usable, so the owner is told of it once, and told is 1
-- once that notice is routed. chain counts the probe rows of the target in a row whose resumes were blind, this one
-- included: the backoff and the notice read it. A resume that the step or turn makes progress after clears blind, so
-- the next limit starts a chain of its own. A stuck row's successor inherits its told mark and its account while each
-- resume stays blind, so one such limit is told once.
ALTER TABLE due_resumes ADD COLUMN probe INTEGER NOT NULL DEFAULT 0 CHECK (probe IN (0, 1));
ALTER TABLE due_resumes ADD COLUMN since INTEGER NOT NULL DEFAULT 0;
ALTER TABLE due_resumes ADD COLUMN attempt INTEGER NOT NULL DEFAULT 0;
ALTER TABLE due_resumes ADD COLUMN blind INTEGER NOT NULL DEFAULT 0 CHECK (blind IN (0, 1));
ALTER TABLE due_resumes ADD COLUMN stuck INTEGER NOT NULL DEFAULT 0 CHECK (stuck IN (0, 1));
ALTER TABLE due_resumes ADD COLUMN told INTEGER NOT NULL DEFAULT 0 CHECK (told IN (0, 1));
ALTER TABLE due_resumes ADD COLUMN account TEXT NOT NULL DEFAULT '';
ALTER TABLE due_resumes ADD COLUMN chain INTEGER NOT NULL DEFAULT 0;

-- Every limit is resumed by a due row now, so the usage-limit notice that listed the limited steps, and its told marks,
-- go, and so does a pending notice of that kind, which no orreryd rebuilds any more. A limit that its resumes cannot clear
-- is told on its epic instead (see stuck above).
DROP TABLE told_limit_steps;
DELETE FROM pending_notices WHERE source_kind = 'limit';
-- Nothing writes a limit notice any more, so its key goes from the notices: the pushed limit rows and the pending
-- notices' limit key. 00133_tell_audience.sql drops it from the notice history.
DROP TABLE pushed_limit_notices;
ALTER TABLE pending_notices DROP COLUMN limit_key;

-- A step that a limit with no known reset holds now, open and with no due row, gets its probe row, so the due pass
-- resumes it. Its id hashes nothing, since no write derives it again: it is the step id prefixed with probe:.
INSERT INTO due_resumes (id, kind, target, resets, state, probe, since, attempt, chain)
SELECT 'probe:step:' || steps.id, 'step', steps.id, 0, 'due', 1, CAST(strftime('%s', 'now') AS INTEGER), 1, 1
FROM steps
WHERE steps.end_value = '' AND steps.loop_limited = 1 AND steps.loop_limit_resets = 0
  AND NOT EXISTS (
      SELECT 1 FROM due_resumes WHERE due_resumes.kind = 'step' AND due_resumes.target = steps.id
        AND due_resumes.state = 'due'
  );

-- So does an epic that a planner turn's limit paused with no due row.
INSERT INTO due_resumes (id, kind, target, resets, state, probe, since, attempt, chain)
SELECT 'probe:epic:' || epics.id, 'epic', epics.id, 0, 'due', 1, CAST(strftime('%s', 'now') AS INTEGER), 1, 1
FROM epics
WHERE epics.paused = 1 AND epics.pause_source = 'limit'
  AND NOT EXISTS (
      SELECT 1 FROM due_resumes WHERE due_resumes.kind = 'epic' AND due_resumes.target = epics.id
        AND due_resumes.state = 'due'
  );

-- +goose Down
ALTER TABLE pending_notices ADD COLUMN limit_key TEXT NOT NULL DEFAULT '';
CREATE TABLE pushed_limit_notices (
    limit_key TEXT PRIMARY KEY,
    time INTEGER NOT NULL
);
-- A probe row has no reset to wait for at the version before, so the Down deletes the probe rows, and the limits they
-- would resume wait on a command again. The told marks come back empty, so a limit held then is told again.
CREATE TABLE told_limit_steps (
    limit_key TEXT NOT NULL,
    step TEXT NOT NULL,
    PRIMARY KEY (limit_key, step)
);
DELETE FROM due_resumes WHERE probe = 1;
ALTER TABLE due_resumes DROP COLUMN chain;
ALTER TABLE due_resumes DROP COLUMN account;
ALTER TABLE due_resumes DROP COLUMN told;
ALTER TABLE due_resumes DROP COLUMN stuck;
ALTER TABLE due_resumes DROP COLUMN blind;
ALTER TABLE due_resumes DROP COLUMN attempt;
ALTER TABLE due_resumes DROP COLUMN since;
ALTER TABLE due_resumes DROP COLUMN probe;
