-- +goose Up
-- The build of the orreryd that ended a node check. An empty build is a check ended with none, as every check stored
-- before this column reads as.
ALTER TABLE epic_node_checks ADD COLUMN build TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE epic_node_checks DROP COLUMN build;
