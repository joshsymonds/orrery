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
