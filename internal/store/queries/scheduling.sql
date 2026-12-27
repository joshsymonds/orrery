-- name: GetSchedulingRecord :one
SELECT version, data FROM scheduling_records WHERE key = $1;

-- name: InsertSchedulingRecord :execrows
INSERT INTO scheduling_records (key, version, data)
VALUES (sqlc.arg(key), 1, sqlc.arg(data))
ON CONFLICT (key) DO NOTHING;

-- Replaces only the version just before the given one.

-- name: ReplaceSchedulingRecord :execrows
UPDATE scheduling_records
SET version = sqlc.arg(version), data = sqlc.arg(data)
WHERE key = sqlc.arg(key) AND version = sqlc.arg(version) - 1;

-- Read both revisions from one snapshot. A cache hit needs only the revisions.
-- name: GetFleetParts :one
SELECT a.version,
       COALESCE(h.version, 0)::bigint AS history_version,
       CASE WHEN a.version <> sqlc.arg(active_version)::bigint THEN a.data END::bytea AS active,
       CASE WHEN h.version <> sqlc.arg(history_version)::bigint THEN h.data END::bytea AS history
FROM scheduling_records a
LEFT JOIN scheduling_records h ON h.key = 'fleet.settled'
WHERE a.key = 'fleet';

-- The active record's CAS in the same transaction fences history updates.
-- name: SaveFleetHistory :exec
INSERT INTO scheduling_records (key, version, data)
VALUES ('fleet.settled', sqlc.arg(version), sqlc.arg(data))
ON CONFLICT (key) DO UPDATE SET version = excluded.version, data = excluded.data;
