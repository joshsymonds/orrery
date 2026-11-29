-- +goose Up
-- A stall of an epic that holds a planner park is compared with the earlier stalls of that park by the epic's
-- structure: its tasks, its node runs with their attempts, its park and its stored base, since a planner action, taken
-- or refused, moves none of them by itself. park is the seq of the epic's latest park row when the stall was found, 0
-- for none, base the stored base, and halted is 1 on the stall that found that structure unchanged since an earlier
-- stall of the park and stopped waking the planner, telling the steerer what moves the epic instead. A stall stored
-- before this migration reads park 0, base '' and halted 0.
ALTER TABLE epic_stalls ADD COLUMN park INTEGER NOT NULL DEFAULT 0;
ALTER TABLE epic_stalls ADD COLUMN base TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_stalls ADD COLUMN halted INTEGER NOT NULL DEFAULT 0 CHECK (halted IN (0, 1));

-- A stall park is a planner park now: the planner settles it with the stall cause, which says why each idle task is
-- idle, in front of it, and no question asks the owner. An epic parked stall when this migration runs holds the park
-- question the stall class opened, so it goes to the planner. Each open park question of it is closed as overtaken, since
-- the epic moves on without its answer, with the note and the tell an overtaken question gets (store.overtakeQuestion).
-- The park is stored as the epic's next row of epic_parks, as store.parkPlanner stores a planner park: class stall, no
-- subject, a chain of its own numbered by its seq, the park reason, and the epic's stored base and candidate. A pending
-- park trigger whose cause is the park reason wakes the planner, with its id numbered one past the epic's triggers, as
-- store.insertParkTrigger numbers it, unless the epic is in a final phase, which takes no trigger (store.FinalPhase).
-- The epic's changed time moves, as a decision's does. The Up is idempotent: a stall park that already has its row, or
-- its pending trigger, gets no second one, so an Up after the Down, which changes nothing, adds nothing.
INSERT INTO epic_decisions (epic, seq, client_id, text, time, question, maker, maker_session, recipient)
SELECT question.epic,
       (SELECT COALESCE(MAX(decision.seq), 0) FROM epic_decisions AS decision WHERE decision.epic = question.epic)
           + ROW_NUMBER() OVER (PARTITION BY question.epic ORDER BY question.seq),
       'overtaken:Q' || question.seq,
       'Q' || question.seq || ' park closed as overtaken: a stall park is the planner''s to settle now, so the '
           || 'planner answers the park.',
       CAST(strftime('%s', 'now') AS INTEGER), 0, 'orreryd', '', ''
FROM epic_questions AS question
JOIN epics AS held ON held.id = question.epic
WHERE held.park_class = 'stall' AND question.state = 'open' AND question.label = 'park';

INSERT INTO epic_tells (epic, seq, text, at)
SELECT question.epic,
       (SELECT COALESCE(MAX(tell.seq), 0) FROM epic_tells AS tell WHERE tell.epic = question.epic)
           + ROW_NUMBER() OVER (PARTITION BY question.epic ORDER BY question.seq),
       'Q' || question.seq || ' park is overtaken and takes no answer: a stall park is the planner''s to settle now, '
           || 'so the planner answers the park.',
       CAST(strftime('%s', 'now') AS INTEGER)
FROM epic_questions AS question
JOIN epics AS held ON held.id = question.epic
WHERE held.park_class = 'stall' AND question.state = 'open' AND question.label = 'park';

UPDATE epic_questions SET state = 'overtaken'
WHERE state = 'open' AND label = 'park'
  AND epic IN (SELECT held.id FROM epics AS held WHERE held.park_class = 'stall');

INSERT INTO epic_parks (epic, seq, class, subject, chain, reason, created, stored_base, candidate)
SELECT held.id,
       (SELECT COALESCE(MAX(park.seq), 0) FROM epic_parks AS park WHERE park.epic = held.id) + 1,
       'stall', '',
       (SELECT COALESCE(MAX(park.seq), 0) FROM epic_parks AS park WHERE park.epic = held.id) + 1,
       held.parked, CAST(strftime('%s', 'now') AS INTEGER), held.stored_base, held.candidate
FROM epics AS held
WHERE held.park_class = 'stall'
  AND NOT EXISTS (
      SELECT 1 FROM epic_parks AS park WHERE park.epic = held.id AND park.class = 'stall' AND park.reason = held.parked
  );

INSERT INTO epic_triggers (epic, id, cause, state, turn, created)
SELECT held.id,
       'park:' || ((SELECT COUNT(*) FROM epic_triggers AS stored WHERE stored.epic = held.id) + 1),
       held.parked, 'pending', 0, CAST(strftime('%s', 'now') AS INTEGER)
FROM epics AS held
WHERE held.park_class = 'stall'
  AND held.phase NOT IN ('met_at_base', 'released', 'done', 'closed_superseded', 'closed_shipped', 'closed_abandoned')
  AND NOT EXISTS (
      SELECT 1 FROM epic_triggers AS stored
      WHERE stored.epic = held.id AND stored.state = 'pending' AND stored.cause = held.parked AND stored.id LIKE 'park:%'
  );

UPDATE epics SET changed = CAST(strftime('%s', 'now') AS INTEGER) WHERE park_class = 'stall';

-- +goose Down
-- The stall columns go. An epic this migration handed to the planner stays the planner's, with its park row and
-- trigger, and its overtaken question stays overtaken.
ALTER TABLE epic_stalls DROP COLUMN halted;
ALTER TABLE epic_stalls DROP COLUMN base;
ALTER TABLE epic_stalls DROP COLUMN park;
