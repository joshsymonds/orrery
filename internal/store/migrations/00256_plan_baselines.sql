-- +goose Up
-- A plan baseline has one physical node check. Only that row owns a
-- worktree, grant and process sample. Readers keep their own node identity.
ALTER TABLE epic_node_checks ADD COLUMN sample TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_node_checks ADD COLUMN sample_key TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_node_checks ADD COLUMN sample_note TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX node_live_sample ON epic_node_checks(sample_key)
    WHERE state='running' AND sample='' AND sample_key<>'';
CREATE INDEX node_sample_readers ON epic_node_checks(sample) WHERE sample<>'';
CREATE INDEX node_sample_history ON epic_node_checks(sample_key,created,id) WHERE sample_key<>'';

-- +goose Down
DROP INDEX node_sample_history;
DROP INDEX node_sample_readers;
DROP INDEX node_live_sample;
ALTER TABLE epic_node_checks DROP COLUMN sample_note;
ALTER TABLE epic_node_checks DROP COLUMN sample_key;
ALTER TABLE epic_node_checks DROP COLUMN sample;
