-- +goose Up
-- epic_waits holds the waits an epic holds: a planner's choice to wait for the words in for until the conditions in until
-- hold, or until the deadline. until is a JSON array of its conditions, and decision is the id of the decision that made
-- the wait: action-<turn>-<position>, or the decision of the answer that chose it. start, check_every and max_wait are in
-- seconds, and next_check and deadline are unix seconds. checks and wakes count the checks run and the wakes made; the
-- last of each is used in the ids wait-check:<seq>:<n> and wait:<seq>:<n>. seen is a JSON array of what each condition
-- last showed, in the order of until. state is standing while the wait holds the epic, or ended, and ended and ended_by
-- record when it ended and what ended it. deadline_question is the seq of the question the deadline asked, 0 when none.
-- Like every epic table, its epic column moves the epic's revision through the store's pre-update hook, so no trigger is
-- made (see 00072_epic_revisions_table.sql). The partial index allows one standing wait per epic.
CREATE TABLE epic_waits (
    epic TEXT NOT NULL,
    seq INTEGER NOT NULL,
    words TEXT NOT NULL,
    until TEXT NOT NULL,
    decision TEXT NOT NULL,
    start INTEGER NOT NULL,
    check_every INTEGER NOT NULL,
    max_wait INTEGER NOT NULL,
    next_check INTEGER NOT NULL,
    deadline INTEGER NOT NULL,
    checks INTEGER NOT NULL DEFAULT 0,
    wakes INTEGER NOT NULL DEFAULT 0,
    seen TEXT NOT NULL DEFAULT '[]',
    state TEXT NOT NULL CHECK (state IN ('standing', 'ended')),
    ended INTEGER NOT NULL DEFAULT 0,
    ended_by TEXT NOT NULL DEFAULT '',
    deadline_question INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (epic, seq)
);
CREATE UNIQUE INDEX epic_waits_standing ON epic_waits (epic) WHERE state = 'standing';

-- A question offers other unless it says otherwise. Every question stored before this column offered it, and the default
-- keeps it so.
ALTER TABLE epic_questions ADD COLUMN offers_other INTEGER NOT NULL DEFAULT 1;

-- +goose Down
ALTER TABLE epic_questions DROP COLUMN offers_other;
DROP TABLE epic_waits;
