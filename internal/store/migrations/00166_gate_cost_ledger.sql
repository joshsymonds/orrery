-- +goose Up
-- The ledger of gate runs: one row per run of a capture, a node check or a step gate, with what the run measured.
-- project is the project the run belongs to, and kind is capture, node check or step gate. argv is the command as a
-- JSON array. cpu_usec and peak_bytes are the CPU time, in microseconds, and the peak memory, in bytes, the run
-- measured. killed is 1 for a run killed at its memory cap or its time limit, and 0 otherwise. ended is unix seconds.
CREATE TABLE gate_costs (
    id INTEGER PRIMARY KEY,
    project TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('capture', 'node check', 'step gate')),
    argv TEXT NOT NULL,
    cpu_usec INTEGER NOT NULL,
    peak_bytes INTEGER NOT NULL,
    killed INTEGER NOT NULL,
    ended INTEGER NOT NULL
);
CREATE INDEX gate_costs_argv ON gate_costs (project, argv);
CREATE INDEX gate_costs_kind ON gate_costs (project, kind);

-- +goose Down
DROP TABLE gate_costs;
