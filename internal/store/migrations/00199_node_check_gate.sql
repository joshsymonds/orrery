-- +goose Up
-- The gate a node check runs: the name of the gate of the workflow whose check a gate, integrate or cost node starts, so a
-- report that names the gate can be matched to its check. A command, reproduction or release step check has no gate and
-- keeps ''. A check stored before this column was added reads back ''.
ALTER TABLE epic_node_checks ADD COLUMN gate TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE epic_node_checks DROP COLUMN gate;
