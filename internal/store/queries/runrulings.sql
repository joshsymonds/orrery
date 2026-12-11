-- The rulings made on a grant's runs, which migration 00224 adds.

-- name: InsertRunRuling :one
INSERT INTO run_rulings (grant, epic, task, at, who, woke, choice, reason, next_look)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ListRunRulings :many
SELECT * FROM run_rulings WHERE grant = ? ORDER BY at DESC, id DESC;

-- name: LastRunRuling :one
SELECT * FROM run_rulings
WHERE grant = sqlc.arg(grant) AND at >= sqlc.arg(earliest) AND at <= sqlc.arg(latest)
ORDER BY at DESC, id DESC
LIMIT 1;
