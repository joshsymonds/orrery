-- +goose Up
-- A planner park stored bound waits on a call the planner no longer makes, so it moves to planner, which the planner
-- answers. The park an epic holds as its planner park gets the pending trigger park:<n> that wakes the planner for it,
-- n the park's seq and the park's reason its cause, unless the epic already holds that trigger. An epic in a final
-- phase gets none, as insertTrigger gives it, since no planner turn runs for such an epic. The trigger is added before
-- the state moves, while the park still reads bound. A retry_bound park is handed_over now: the epic's park class and
-- each park row's class move with it, and the epic's open park question stays open, offering retry as before. SQLite
-- cannot alter a CHECK in place, so epic_parks is rebuilt with every column it has and each row kept, and its state
-- admits planner and owner only.
INSERT INTO epic_triggers (epic, id, cause, state, turn, created)
SELECT p.epic, 'park:' || p.seq, p.reason, 'pending', 0, p.created
FROM epic_parks AS p
JOIN epics AS e ON e.id = p.epic
WHERE p.state = 'bound'
    AND p.seq = (SELECT MAX(seq) FROM epic_parks WHERE epic = p.epic)
    AND e.parked != ''
    AND e.park_class IN ('node', 'task', 'loop', 'not_built', 'release_step')
    AND e.phase NOT IN ('met_at_base', 'released', 'done', 'closed_superseded', 'closed_shipped', 'closed_abandoned')
    AND NOT EXISTS (SELECT 1 FROM epic_triggers AS t WHERE t.epic = p.epic AND t.id = 'park:' || p.seq);

UPDATE epics SET park_class = 'handed_over' WHERE park_class = 'retry_bound';
UPDATE epic_parks SET class = 'handed_over' WHERE class = 'retry_bound';
UPDATE epic_parks SET state = 'planner' WHERE state = 'bound';

ALTER TABLE epic_parks RENAME TO epic_parks_before;
CREATE TABLE epic_parks (
    epic TEXT NOT NULL,
    seq INTEGER NOT NULL,
    class TEXT NOT NULL,
    subject TEXT NOT NULL,
    chain INTEGER NOT NULL,
    reason TEXT NOT NULL,
    created INTEGER NOT NULL,
    state TEXT NOT NULL DEFAULT 'planner' CHECK (state IN ('planner', 'owner')),
    stored_base TEXT NOT NULL DEFAULT '',
    candidate TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, seq)
);
INSERT INTO epic_parks (epic, seq, class, subject, chain, reason, created, state, stored_base, candidate)
SELECT epic, seq, class, subject, chain, reason, created, state, stored_base, candidate FROM epic_parks_before;
DROP TABLE epic_parks_before;

-- +goose Down
-- The class comes back as retry_bound, and the state admits bound again. Nothing moves back to bound: the Up does not
-- record which parks it moved from it, so a park the Up moved to planner stays planner. The triggers the Up added stay.
ALTER TABLE epic_parks RENAME TO epic_parks_before;
CREATE TABLE epic_parks (
    epic TEXT NOT NULL,
    seq INTEGER NOT NULL,
    class TEXT NOT NULL,
    subject TEXT NOT NULL,
    chain INTEGER NOT NULL,
    reason TEXT NOT NULL,
    created INTEGER NOT NULL,
    state TEXT NOT NULL DEFAULT 'planner' CHECK (state IN ('planner', 'bound', 'owner')),
    stored_base TEXT NOT NULL DEFAULT '',
    candidate TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, seq)
);
INSERT INTO epic_parks (epic, seq, class, subject, chain, reason, created, state, stored_base, candidate)
SELECT epic, seq, class, subject, chain, reason, created, state, stored_base, candidate FROM epic_parks_before;
DROP TABLE epic_parks_before;

UPDATE epic_parks SET class = 'retry_bound' WHERE class = 'handed_over';
UPDATE epics SET park_class = 'retry_bound' WHERE park_class = 'handed_over';
