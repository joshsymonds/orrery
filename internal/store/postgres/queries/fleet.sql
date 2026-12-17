-- The fleet tables, which migration 00214 adds: each machine's measured size and each request waiting for a machine.

-- name: UpsertFleetMachine :exec
INSERT INTO fleet_machines (machine, cpus, mem_bytes, updated) VALUES ($1, $2, $3, $4)
ON CONFLICT (machine) DO UPDATE SET cpus = excluded.cpus, mem_bytes = excluded.mem_bytes, updated = excluded.updated;

-- name: ListFleetMachines :many
SELECT * FROM fleet_machines ORDER BY machine;

-- name: InsertFleetWait :exec
INSERT INTO fleet_waits (request, arrival) VALUES ($1, $2)
ON CONFLICT (request) DO NOTHING;

-- name: GetFleetWait :one
SELECT * FROM fleet_waits WHERE request = $1;

-- name: DeleteFleetWait :exec
DELETE FROM fleet_waits WHERE request = $1;

-- name: ListFleetWaits :many
SELECT * FROM fleet_waits ORDER BY arrival, request;

-- name: UpsertFleetHost :exec
INSERT INTO fleet_hosts (name, class, state, cpus, mem_bytes, gpus, vram_bytes, listed) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (name) DO UPDATE SET class = excluded.class, state = excluded.state, cpus = excluded.cpus,
    mem_bytes = excluded.mem_bytes, gpus = excluded.gpus, vram_bytes = excluded.vram_bytes, listed = excluded.listed;

-- name: SetFleetHostState :execrows
UPDATE fleet_hosts SET state = $1, listed = $2 WHERE name = $3;

-- name: SizeFleetHost :execrows
UPDATE fleet_hosts SET cpus = $1, mem_bytes = $2, gpus = $3, vram_bytes = $4 WHERE name = $5;

-- name: ListFleetHosts :many
SELECT * FROM fleet_hosts ORDER BY name;
