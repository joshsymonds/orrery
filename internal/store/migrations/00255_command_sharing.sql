-- +goose Up
-- A physical producer has an action. A subscriber references that producer.
-- Ordinary commands have neither and retain their original lifecycle.
ALTER TABLE command_runs ADD COLUMN producer INTEGER REFERENCES command_runs(id);
ALTER TABLE command_runs ADD COLUMN action TEXT NOT NULL DEFAULT '';
ALTER TABLE command_runs ADD COLUMN fenced INTEGER NOT NULL DEFAULT 0;
ALTER TABLE command_runs ADD COLUMN admitted INTEGER NOT NULL DEFAULT 0;
ALTER TABLE command_runs ADD COLUMN legacy_watch INTEGER NOT NULL DEFAULT 1;
CREATE UNIQUE INDEX command_live_action ON command_runs(action)
    WHERE action <> '' AND state <> 'ended' AND fenced = 0;
CREATE INDEX command_subscribers ON command_runs(producer) WHERE producer IS NOT NULL;

-- +goose Down
DROP INDEX command_subscribers;
DROP INDEX command_live_action;
ALTER TABLE command_runs DROP COLUMN legacy_watch;
ALTER TABLE command_runs DROP COLUMN admitted;
ALTER TABLE command_runs DROP COLUMN fenced;
ALTER TABLE command_runs DROP COLUMN action;
ALTER TABLE command_runs DROP COLUMN producer;
