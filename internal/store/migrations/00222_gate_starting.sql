-- +goose Up
-- The starting requirement a command gate declares, four fields of an epic's gate. cores and gpu are numbers of CPUs and
-- GPUs, and memory and vram are byte sizes such as 3G. Each is 0 or '' when the gate declares none, so every stored gate
-- reads back with no starting requirement, as it did before these columns.
ALTER TABLE epic_gates ADD COLUMN cores REAL NOT NULL DEFAULT 0;
ALTER TABLE epic_gates ADD COLUMN memory TEXT NOT NULL DEFAULT '';
ALTER TABLE epic_gates ADD COLUMN gpu REAL NOT NULL DEFAULT 0;
ALTER TABLE epic_gates ADD COLUMN vram TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE epic_gates DROP COLUMN vram;
ALTER TABLE epic_gates DROP COLUMN gpu;
ALTER TABLE epic_gates DROP COLUMN memory;
ALTER TABLE epic_gates DROP COLUMN cores;
