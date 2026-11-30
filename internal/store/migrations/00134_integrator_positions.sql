-- +goose Up
-- The release integrator runs one round for each generation of a release run's candidate, recorded at the position
-- generation + 1. It once ran up to three rounds of a generation, recorded at 3 * generation + 1 to 3 * generation + 3,
-- and the one round kept the first round's position since. So the rows a store holds are moved to the positions the one
-- round has: a generation's first round, at 3 * generation + 1, moves to generation + 1, through negative positions so
-- that no move meets a row not yet moved. A generation's second and third rounds, which no read has used since the one
-- round, cannot take a position of their own beside the first, and leave the table. They are history, so each is kept
-- whole, at its old position, in archived_release_integrator_rounds with the unix second it was archived. Nothing reads
-- the archive; the Down puts its rows back.
CREATE TABLE archived_release_integrator_rounds (
    epic TEXT NOT NULL,
    part TEXT NOT NULL,
    position INTEGER NOT NULL,
    attempt INTEGER NOT NULL,
    step TEXT NOT NULL,
    start TEXT NOT NULL,
    head TEXT NOT NULL,
    finish TEXT NOT NULL,
    commits TEXT NOT NULL,
    evidence TEXT NOT NULL,
    passed BOOLEAN NOT NULL,
    reason TEXT NOT NULL,
    at INTEGER NOT NULL,
    archived INTEGER NOT NULL,
    PRIMARY KEY (epic, part, position, attempt)
);
INSERT INTO archived_release_integrator_rounds
    (epic, part, position, attempt, step, start, head, finish, commits, evidence, passed, reason, at, archived)
SELECT epic, part, position, attempt, step, start, head, finish, commits, evidence, passed, reason, at,
       CAST(strftime('%s', 'now') AS INTEGER)
FROM epic_release_runs WHERE part = 'integrator' AND (position - 1) % 3 <> 0;
DELETE FROM epic_release_runs WHERE part = 'integrator' AND (position - 1) % 3 <> 0;
UPDATE epic_release_runs SET position = -((position - 1) / 3 + 1) WHERE part = 'integrator';
UPDATE epic_release_runs SET position = -position WHERE part = 'integrator';

-- +goose Down
-- The positions move back to 3 * generation + 1, then the later rounds come back from the archive at their old
-- positions, which no first round holds, and the archive goes.
UPDATE epic_release_runs SET position = -((position - 1) * 3 + 1) WHERE part = 'integrator';
UPDATE epic_release_runs SET position = -position WHERE part = 'integrator';
INSERT INTO epic_release_runs
    (epic, part, position, attempt, step, start, head, finish, commits, evidence, passed, reason, at)
SELECT epic, part, position, attempt, step, start, head, finish, commits, evidence, passed, reason, at
FROM archived_release_integrator_rounds;
DROP TABLE archived_release_integrator_rounds;
