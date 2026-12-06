-- +goose Up
-- The Go module path of the repository a node check ran in, read on its host once the check ended, which keys the
-- packages of the failures the check records. '' when the repository has no readable go.mod, which a check ended before
-- this column was added reads back as.
ALTER TABLE epic_node_checks ADD COLUMN module TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE epic_node_checks DROP COLUMN module;
