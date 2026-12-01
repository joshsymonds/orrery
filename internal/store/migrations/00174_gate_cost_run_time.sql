-- +goose Up
-- The wall-clock run time of a gate run in the ledger, in microseconds: from the gate's launch under its grant to its end.
-- A row stored before this column was added reads as 0, which is unmeasured run time.
ALTER TABLE gate_costs ADD COLUMN run_usec INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE gate_costs DROP COLUMN run_usec;
