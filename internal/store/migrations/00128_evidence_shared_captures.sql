-- +goose Up
-- When a capture's grant was recorded: the time it started running. A capture stored before this column was added has no
-- start, and stays zero.
ALTER TABLE evidence_captures ADD COLUMN started INTEGER NOT NULL DEFAULT 0;

-- Whether the gatherer has reported progress: 1 once MarkEvidenceGathererProgress has marked it, 0 until then.
ALTER TABLE evidence_gatherers ADD COLUMN progress INTEGER NOT NULL DEFAULT 0;

-- The reason a gatherer gave for the briefs it left unattached when it ended. Empty for a gatherer that ended without one.
ALTER TABLE evidence_gatherers ADD COLUMN end_reason TEXT NOT NULL DEFAULT '';

-- The gatherer steps that held each captured run, so a run keeps its history after a gatherer releases it.
CREATE TABLE evidence_brief_gatherers (
    run TEXT NOT NULL,
    step TEXT NOT NULL,
    PRIMARY KEY (run, step)
);

-- +goose Down
DROP TABLE evidence_brief_gatherers;
ALTER TABLE evidence_gatherers DROP COLUMN end_reason;
ALTER TABLE evidence_gatherers DROP COLUMN progress;
ALTER TABLE evidence_captures DROP COLUMN started;
