-- The fleet tables, which migration 00214 adds: each machine's measured size and each request waiting for a machine.

-- name: UpsertFleetMachine :exec
INSERT INTO fleet_machines (machine, cpus, mem_bytes, updated) VALUES (?, ?, ?, ?)
ON CONFLICT (machine) DO UPDATE SET cpus = excluded.cpus, mem_bytes = excluded.mem_bytes, updated = excluded.updated;

-- name: ListFleetMachines :many
SELECT * FROM fleet_machines ORDER BY machine;

-- name: InsertFleetWait :exec
INSERT INTO fleet_waits (request, arrival) VALUES (?, ?)
ON CONFLICT (request) DO NOTHING;

-- name: GetFleetWait :one
SELECT * FROM fleet_waits WHERE request = ?;

-- name: DeleteFleetWait :exec
DELETE FROM fleet_waits WHERE request = ?;

-- name: ListFleetWaits :many
SELECT * FROM fleet_waits ORDER BY arrival, request;

-- name: UpsertFleetHost :exec
INSERT INTO fleet_hosts (name, class, state, cpus, mem_bytes, gpus, vram_bytes, listed) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (name) DO UPDATE SET class = excluded.class, state = excluded.state, cpus = excluded.cpus,
    mem_bytes = excluded.mem_bytes, gpus = excluded.gpus, vram_bytes = excluded.vram_bytes, listed = excluded.listed;

-- name: SetFleetHostState :execrows
UPDATE fleet_hosts SET state = ?, listed = ? WHERE name = ?;

-- name: SizeFleetHost :execrows
UPDATE fleet_hosts SET cpus = ?, mem_bytes = ?, gpus = ?, vram_bytes = ? WHERE name = ?;

-- name: ListFleetHosts :many
SELECT * FROM fleet_hosts ORDER BY name;
