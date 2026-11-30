-- +goose Up
-- A brief a gatherer crashed holding goes to the next gatherer, until a gatherer given that brief crashes the way an
-- earlier gatherer given it did. evidence_runs.gatherer names only the gatherer holding a brief now, so each gatherer
-- given a brief is recorded here at its end: run is the brief, step the gatherer's step, and crash_end the end its step
-- crashed with, '' for a gatherer that ended done or that a restart ended, which nothing is compared with.
CREATE TABLE evidence_brief_gatherers (
    run TEXT NOT NULL,
    step TEXT NOT NULL,
    crash_end TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (run, step)
);

-- +goose Down
DROP TABLE evidence_brief_gatherers;
