-- +goose Up
-- The fleet tables hold what the fleet's queue needs to fit a check to a machine. fleet_machines holds each machine's
-- measured size, its cores and memory as a run reported them, and when they were updated, in unix milliseconds. fleet_waits
-- holds each request that waits for a machine with room for it, and when it arrived, in unix milliseconds. Neither table
-- has a host column: a fleet is not one host.
CREATE TABLE fleet_machines (
    machine TEXT PRIMARY KEY,
    cpus INTEGER NOT NULL,
    mem_bytes INTEGER NOT NULL,
    updated INTEGER NOT NULL
);
CREATE TABLE fleet_waits (
    request TEXT PRIMARY KEY,
    arrival INTEGER NOT NULL
);

-- The queue times of a process run: when it was queued and when it was granted a machine, in unix milliseconds, and the
-- work it did, in microseconds. Each is NULL when unknown.
ALTER TABLE process_runs ADD COLUMN queued_at INTEGER;
ALTER TABLE process_runs ADD COLUMN granted_at INTEGER;
ALTER TABLE process_runs ADD COLUMN work_usec INTEGER;

-- +goose Down
ALTER TABLE process_runs DROP COLUMN work_usec;
ALTER TABLE process_runs DROP COLUMN granted_at;
ALTER TABLE process_runs DROP COLUMN queued_at;
DROP TABLE fleet_waits;
DROP TABLE fleet_machines;
