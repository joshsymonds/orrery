-- +goose Up
-- Only the current obstacle of each task. History stays in host calls and
-- planner triggers. Observation timestamps must not wake execution.
CREATE TABLE build_blockages (
    change_id TEXT NOT NULL REFERENCES epics(id) ON DELETE CASCADE,
    task INTEGER NOT NULL,
    position TEXT NOT NULL,
    episode TEXT NOT NULL,
    problem TEXT NOT NULL,
    since INTEGER NOT NULL,
    observed INTEGER NOT NULL,
    attention TEXT NOT NULL DEFAULT '',
    PRIMARY KEY(change_id,task)
) WITHOUT ROWID;

-- +goose StatementBegin
CREATE TRIGGER build_block_moved AFTER UPDATE ON epic_tasks
WHEN OLD.status <> NEW.status OR OLD.stage <> NEW.stage OR OLD.base <> NEW.base
  OR OLD.generation <> NEW.generation OR OLD.proof_pos <> NEW.proof_pos
  OR OLD.revision <> NEW.revision OR OLD.held <> NEW.held
BEGIN
    DELETE FROM build_blockages WHERE change_id=NEW.epic AND task=NEW.seq;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER build_block_resolved AFTER DELETE ON build_blockages
BEGIN
    UPDATE epic_triggers SET state='consumed'
    WHERE epic=OLD.change_id AND id=OLD.episode AND state='pending'
      AND NOT EXISTS (SELECT 1 FROM build_blockages WHERE change_id=OLD.change_id AND episode=OLD.episode);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER build_block_resolved;
DROP TRIGGER build_block_moved;
DROP TABLE build_blockages;
