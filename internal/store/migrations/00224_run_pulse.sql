-- +goose Up
-- The grant a process run ran under, empty when none, and the longest stall and the time held a run measured, in
-- microseconds, NULL when not measured. A run recorded before this migration reads back with no grant and no measure.
ALTER TABLE process_runs ADD COLUMN longest_stall_usec INTEGER;
ALTER TABLE process_runs ADD COLUMN held_usec INTEGER;
ALTER TABLE process_runs ADD COLUMN grant TEXT NOT NULL DEFAULT '';

-- A ruling made on a grant's run: the line that woke it, what was chosen and why, and when the run is next to be looked
-- at, NULL for none. grant is the grant ruled on, epic and task the work it was for, and at the time it was made, in
-- unix milliseconds.
CREATE TABLE run_rulings (
    id INTEGER PRIMARY KEY,
    grant TEXT NOT NULL,
    epic TEXT NOT NULL DEFAULT '',
    task TEXT NOT NULL DEFAULT '',
    at INTEGER NOT NULL,
    who TEXT NOT NULL,
    woke TEXT NOT NULL DEFAULT '',
    choice TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    next_look INTEGER
);
CREATE INDEX run_rulings_grant_at ON run_rulings (grant, at);

-- +goose Down
DROP INDEX run_rulings_grant_at;
DROP TABLE run_rulings;
ALTER TABLE process_runs DROP COLUMN grant;
ALTER TABLE process_runs DROP COLUMN held_usec;
ALTER TABLE process_runs DROP COLUMN longest_stall_usec;
