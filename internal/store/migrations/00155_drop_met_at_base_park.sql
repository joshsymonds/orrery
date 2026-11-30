-- +goose Up
-- The Met at base park is gone: no code parks an evidence run for Requirements it judged holding at the epic's base, and
-- an evidence node at base that finds one ends passed with a tell instead. Its question's drop and end choices, the
-- met_at_base phase that end set, its park class, the epic_met_at_base table and the epic_requirements.dropped_by
-- column that drop set go with it.
--
-- What the migration removes or rewrites is history, so it is kept first, each row with the unix second it was archived.
-- Nothing reads the archives; the Down puts them back. archived_met_at_base keeps each epic_met_at_base row whole, and
-- run_added marks the row whose park question run this migration adds, since no run of its question was stored.
-- archived_met_at_base_drops keeps each Requirement's drop, by epic and position with its id. archived_met_at_base_epics
-- keeps the phase, closer, park and pause of each epic the migration changes: one in met_at_base, or parked under that
-- class. archived_met_at_base_questions keeps the state and choices of each open question the migration rewrites or
-- overtakes.
CREATE TABLE archived_met_at_base (
    epic TEXT NOT NULL,
    question INTEGER NOT NULL,
    path TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    requirements TEXT NOT NULL,
    run_added INTEGER NOT NULL CHECK (run_added IN (0, 1)),
    archived INTEGER NOT NULL,
    PRIMARY KEY (epic, question)
);
INSERT INTO archived_met_at_base (epic, question, path, attempt, requirements, run_added, archived)
SELECT m.epic, m.question, m.path, m.attempt, m.requirements,
       CASE WHEN q.state = 'open' AND NOT EXISTS (
           SELECT 1 FROM epic_park_question_runs AS r WHERE r.epic = m.epic AND r.question = m.question
       ) THEN 1 ELSE 0 END,
       CAST(strftime('%s', 'now') AS INTEGER)
FROM epic_met_at_base AS m
LEFT JOIN epic_questions AS q ON q.epic = m.epic AND q.seq = m.question;

CREATE TABLE archived_met_at_base_drops (
    epic TEXT NOT NULL,
    position INTEGER NOT NULL,
    requirement TEXT NOT NULL,
    dropped_by INTEGER NOT NULL,
    archived INTEGER NOT NULL,
    PRIMARY KEY (epic, position)
);
INSERT INTO archived_met_at_base_drops (epic, position, requirement, dropped_by, archived)
SELECT epic, position, id, dropped_by, CAST(strftime('%s', 'now') AS INTEGER)
FROM epic_requirements WHERE dropped_by <> 0;

CREATE TABLE archived_met_at_base_epics (
    id TEXT PRIMARY KEY,
    phase TEXT NOT NULL,
    closed_by TEXT NOT NULL,
    parked TEXT NOT NULL,
    park_class TEXT NOT NULL,
    paused INTEGER NOT NULL,
    pause_source TEXT NOT NULL,
    archived INTEGER NOT NULL
);
INSERT INTO archived_met_at_base_epics (id, phase, closed_by, parked, park_class, paused, pause_source, archived)
SELECT id, phase, closed_by, parked, park_class, paused, pause_source, CAST(strftime('%s', 'now') AS INTEGER)
FROM epics WHERE phase = 'met_at_base' OR park_class = 'met_at_base';

CREATE TABLE archived_met_at_base_questions (
    epic TEXT NOT NULL,
    seq INTEGER NOT NULL,
    state TEXT NOT NULL,
    choices TEXT NOT NULL,
    recommended TEXT NOT NULL,
    why TEXT NOT NULL,
    confidence TEXT NOT NULL,
    archived INTEGER NOT NULL,
    PRIMARY KEY (epic, seq)
);
INSERT INTO archived_met_at_base_questions (epic, seq, state, choices, recommended, why, confidence, archived)
SELECT epic, seq, state, choices, recommended, why, confidence, CAST(strftime('%s', 'now') AS INTEGER)
FROM epic_questions
WHERE state = 'open' AND (
    (epic, seq) IN (SELECT epic, question FROM epic_met_at_base)
    OR epic IN (SELECT id FROM epics WHERE phase = 'met_at_base')
);

-- An open Met at base park question keeps only its retry choice, which reruns its parked red run: the run's path moves
-- to epic_park_question_runs, where an answer of retry and RetryEpic find the run of every park question, and the
-- question declares retry as every other park question does. Its epic's park takes the empty class, which opens a
-- question park, as the class did.
INSERT OR IGNORE INTO epic_park_question_runs (epic, question, path)
SELECT m.epic, m.question, m.path
FROM epic_met_at_base AS m
JOIN epic_questions AS q ON q.epic = m.epic AND q.seq = m.question
WHERE q.state = 'open';

UPDATE epic_questions
SET choices = '[{"id":"retry","does":"end the park and start a turn on the waiting triggers, as orrery epic retry does"}]',
    recommended = 'retry',
    why = 'no model judges a park; retry runs the epic again on its waiting triggers',
    confidence = 'low'
WHERE state = 'open' AND (epic, seq) IN (SELECT epic, question FROM epic_met_at_base);

UPDATE epics SET park_class = '' WHERE park_class = 'met_at_base';

-- An epic the owner ended in met_at_base had its Requirements already holding at its base, so its change was in the code
-- without it: it becomes closed_shipped, closed by the owner, with no park and no pause, as an owner's shipped close
-- leaves an epic. An epic its owner closed needs no end report, so the move starts none. A question still open on it,
-- such as the final park question a later park opened there, is overtaken, as a close overtakes it, with no decision
-- or tell, since the epic ended before this migration.
UPDATE epic_questions SET state = 'overtaken'
WHERE state = 'open' AND epic IN (SELECT id FROM epics WHERE phase = 'met_at_base');

UPDATE epics
SET phase = 'closed_shipped', closed_by = 'owner', parked = '', park_class = '', paused = 0, pause_source = ''
WHERE phase = 'met_at_base';

-- Dropping dropped_by forgets each owner's drop of a Requirement as met at base. On an epic that has ended, nothing
-- reads a Requirement's drop any more. On an epic still running, the Requirement would count again: its evidence node
-- would start its red and the plan would recapture it. The decision that dropped a Requirement stays among its epic's
-- decisions, where the planner reads it.
DROP TABLE epic_met_at_base;
ALTER TABLE epic_requirements DROP COLUMN dropped_by;

-- +goose Down
-- The table and the column come back, filled from the archives: each Met at base row and each Requirement's drop, each
-- changed epic's phase, closer, park and pause, and each rewritten or overtaken question's state and choices. The park
-- question runs the up step added go, and the archives go.
ALTER TABLE epic_requirements ADD COLUMN dropped_by INTEGER NOT NULL DEFAULT 0;
CREATE TABLE epic_met_at_base (
    epic TEXT NOT NULL,
    question INTEGER NOT NULL,
    path TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    requirements TEXT NOT NULL,
    PRIMARY KEY (epic, question)
);
INSERT INTO epic_met_at_base (epic, question, path, attempt, requirements)
SELECT epic, question, path, attempt, requirements FROM archived_met_at_base;
DELETE FROM epic_park_question_runs
WHERE (epic, question) IN (SELECT epic, question FROM archived_met_at_base WHERE run_added = 1);
UPDATE epic_requirements SET dropped_by = d.dropped_by
FROM archived_met_at_base_drops AS d
WHERE d.epic = epic_requirements.epic AND d.position = epic_requirements.position;
UPDATE epics
SET phase = a.phase, closed_by = a.closed_by, parked = a.parked, park_class = a.park_class, paused = a.paused,
    pause_source = a.pause_source
FROM archived_met_at_base_epics AS a
WHERE a.id = epics.id;
UPDATE epic_questions
SET state = a.state, choices = a.choices, recommended = a.recommended, why = a.why, confidence = a.confidence
FROM archived_met_at_base_questions AS a
WHERE a.epic = epic_questions.epic AND a.seq = epic_questions.seq;
DROP TABLE archived_met_at_base_questions;
DROP TABLE archived_met_at_base_epics;
DROP TABLE archived_met_at_base_drops;
DROP TABLE archived_met_at_base;
