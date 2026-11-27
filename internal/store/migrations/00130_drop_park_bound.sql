-- +goose Up
-- No count sends a planner park to the owner any more: the planner answers every planner park, and a park's chain is
-- the history its turn's prompt shows. A park row so keeps no state of who answers it, and epic_parks.state goes.
-- stored_base and candidate stay, since the history names what moved between two parks of a chain.
--
-- An epic parked retry_bound holds a planner park that a count sent to the owner, so it goes back to the planner. Each
-- open park question of it is closed as overtaken, since the epic moves on without its answer, with the note and the
-- tell an overtaken question gets (store.overtakeQuestion). A pending park trigger whose cause is the park reason wakes
-- the planner, with its id numbered one past the epic's triggers, as store.insertParkTrigger numbers it, unless the
-- epic is in a final phase, which takes no trigger (store.FinalPhase, store.insertTrigger). The park takes
-- the class of the epic's latest park row, the planner park the count sent to the owner, and the epic's changed time
-- moves, as a decision's does. An epic parked retry_bound with no park row, which no write made, keeps its question open
-- and takes the empty class, a park its question answers.
INSERT INTO epic_decisions (epic, seq, client_id, text, time, question, maker, maker_session, recipient)
SELECT question.epic,
       (SELECT COALESCE(MAX(decision.seq), 0) FROM epic_decisions AS decision WHERE decision.epic = question.epic)
           + ROW_NUMBER() OVER (PARTITION BY question.epic ORDER BY question.seq),
       'overtaken:Q' || question.seq,
       'Q' || question.seq || ' park closed as overtaken: no count of the planner''s actions or parks sends a park to '
           || 'the owner any more, so the planner answers the park again.',
       CAST(strftime('%s', 'now') AS INTEGER), 0, 'orreryd', '', ''
FROM epic_questions AS question
JOIN epics AS held ON held.id = question.epic
WHERE held.park_class = 'retry_bound' AND question.state = 'open' AND question.label = 'park'
  AND EXISTS (SELECT 1 FROM epic_parks AS park WHERE park.epic = held.id);

INSERT INTO epic_tells (epic, seq, text, at)
SELECT question.epic,
       (SELECT COALESCE(MAX(tell.seq), 0) FROM epic_tells AS tell WHERE tell.epic = question.epic)
           + ROW_NUMBER() OVER (PARTITION BY question.epic ORDER BY question.seq),
       'Q' || question.seq || ' park is overtaken and takes no answer: no count of the planner''s actions or parks '
           || 'sends a park to the owner any more, so the planner answers the park again.',
       CAST(strftime('%s', 'now') AS INTEGER)
FROM epic_questions AS question
JOIN epics AS held ON held.id = question.epic
WHERE held.park_class = 'retry_bound' AND question.state = 'open' AND question.label = 'park'
  AND EXISTS (SELECT 1 FROM epic_parks AS park WHERE park.epic = held.id);

UPDATE epic_questions SET state = 'overtaken'
WHERE state = 'open' AND label = 'park'
  AND epic IN (
      SELECT held.id FROM epics AS held
      WHERE held.park_class = 'retry_bound' AND EXISTS (SELECT 1 FROM epic_parks AS park WHERE park.epic = held.id)
  );

INSERT INTO epic_triggers (epic, id, cause, state, turn, created)
SELECT held.id,
       'park:' || ((SELECT COUNT(*) FROM epic_triggers AS stored WHERE stored.epic = held.id) + 1),
       held.parked, 'pending', 0, CAST(strftime('%s', 'now') AS INTEGER)
FROM epics AS held
WHERE held.park_class = 'retry_bound' AND EXISTS (SELECT 1 FROM epic_parks AS park WHERE park.epic = held.id)
  AND held.phase NOT IN ('met_at_base', 'released', 'done', 'closed_superseded', 'closed_shipped', 'closed_abandoned');

UPDATE epics SET
    park_class = (SELECT park.class FROM epic_parks AS park WHERE park.epic = epics.id ORDER BY park.seq DESC LIMIT 1),
    changed = CAST(strftime('%s', 'now') AS INTEGER)
WHERE park_class = 'retry_bound' AND EXISTS (SELECT 1 FROM epic_parks AS park WHERE park.epic = epics.id);

UPDATE epics SET park_class = '' WHERE park_class = 'retry_bound';

ALTER TABLE epic_parks DROP COLUMN state;

-- +goose Down
-- The state comes back as planner on every row, a park the planner answers, which every park is under this migration.
-- An epic it handed back to the planner stays the planner's, and its overtaken question stays overtaken.
ALTER TABLE epic_parks ADD COLUMN state TEXT NOT NULL DEFAULT 'planner' CHECK (state IN ('planner', 'bound', 'owner'));
