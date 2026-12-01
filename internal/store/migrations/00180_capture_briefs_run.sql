-- +goose Up
-- evidence_capture_briefs_run lets a read of the captures that answer a brief search by the brief, as the stall check's
-- read of the briefs nothing works on does for each epic on every pass, where the primary key leads with the capture.
CREATE INDEX evidence_capture_briefs_run ON evidence_capture_briefs (run);

-- +goose Down
DROP INDEX evidence_capture_briefs_run;
