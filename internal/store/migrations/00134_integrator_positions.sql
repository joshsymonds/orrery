-- +goose Up
-- The release integrator runs one round for each generation of a release run's candidate, recorded at the position
-- generation + 1. It once ran up to three rounds of a generation, recorded at 3 * generation + 1 to 3 * generation + 3,
-- and the one round kept the first round's position since. So the rows a store holds are moved to the positions the one
-- round has: a generation's first round, at 3 * generation + 1, moves to generation + 1, through negative positions so
-- that no move meets a row not yet moved. A generation's second and third rounds, which no read has used since the one
-- round, cannot take a position of their own beside the first, and are deleted.
DELETE FROM epic_release_runs WHERE part = 'integrator' AND (position - 1) % 3 <> 0;
UPDATE epic_release_runs SET position = -((position - 1) / 3 + 1) WHERE part = 'integrator';
UPDATE epic_release_runs SET position = -position WHERE part = 'integrator';

-- +goose Down
-- The positions move back to 3 * generation + 1. The deleted rounds are not restored.
UPDATE epic_release_runs SET position = -((position - 1) * 3 + 1) WHERE part = 'integrator';
UPDATE epic_release_runs SET position = -position WHERE part = 'integrator';
