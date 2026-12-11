-- +goose Up
-- The fleet's hosts of the launched classes, each with the state its launch left it in. name is the host's instance
-- name; class is the class it was launched as. cpus, mem_bytes, gpus and vram_bytes are the size its runs reported,
-- NULL until a run reports one. listed is when the host was listed, in unix milliseconds, NULL until it is.
CREATE TABLE fleet_hosts (
    name TEXT PRIMARY KEY,
    class TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('launching', 'live', 'gone')),
    cpus INTEGER,
    mem_bytes INTEGER,
    gpus INTEGER,
    vram_bytes INTEGER,
    listed INTEGER
);

-- The runner a process run went through, empty for the requesting host, and the GPUs it kept busy and the peak video
-- memory it used. gpu and peak_vram_bytes are NULL when not measured.
ALTER TABLE process_runs ADD COLUMN runner TEXT NOT NULL DEFAULT '';
ALTER TABLE process_runs ADD COLUMN gpu REAL;
ALTER TABLE process_runs ADD COLUMN peak_vram_bytes INTEGER;

-- +goose Down
ALTER TABLE process_runs DROP COLUMN peak_vram_bytes;
ALTER TABLE process_runs DROP COLUMN gpu;
ALTER TABLE process_runs DROP COLUMN runner;
DROP TABLE fleet_hosts;
