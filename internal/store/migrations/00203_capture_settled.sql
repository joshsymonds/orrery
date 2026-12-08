-- +goose Up
-- settled marks an ended capture whose briefs SettleCaptureBriefs has settled. Until then a capture that has ended is in
-- flight for the briefs it answers, which the gatherer's judge bar and the stall check read. A capture delivered before
-- this column was added had its briefs settled before its delivery, so it starts settled.
ALTER TABLE evidence_captures ADD COLUMN settled INTEGER NOT NULL DEFAULT 0;
UPDATE evidence_captures SET settled = 1 WHERE delivered = 1;

-- +goose Down
ALTER TABLE evidence_captures DROP COLUMN settled;
