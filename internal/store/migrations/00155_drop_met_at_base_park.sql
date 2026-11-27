-- +goose Up
-- The Met at base park is gone: no code parks an evidence run for Requirements it judged holding at the epic's base, and
-- an evidence node at base that finds one ends passed with a tell instead. Its question's drop and end choices, the
-- met_at_base phase that end set, its park class, the epic_met_at_base table and the epic_requirements.dropped_by
-- column that drop set go with it.
--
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
-- would start its red and the plan would recapture it. The owner's store held one dropped Requirement when this was
-- written, R7 of a released epic, and no running epic with one, so no drop of a running epic is lost. The decision
-- that dropped a Requirement stays among its epic's decisions.
DROP TABLE epic_met_at_base;
ALTER TABLE epic_requirements DROP COLUMN dropped_by;

-- +goose Down
-- The table and the column come back empty, and no Requirement is dropped. An epic the up step closed as shipped stays
-- closed_shipped, and an open question keeps its retry choice alone.
ALTER TABLE epic_requirements ADD COLUMN dropped_by INTEGER NOT NULL DEFAULT 0;
CREATE TABLE epic_met_at_base (
    epic TEXT NOT NULL,
    question INTEGER NOT NULL,
    path TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    requirements TEXT NOT NULL,
    PRIMARY KEY (epic, question)
);
