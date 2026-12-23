-- name: GetDelivery :one
SELECT id, version, data, closed FROM deliveries WHERE id = $1;

-- name: ListOpenDeliveries :many
SELECT id, version, data, closed FROM deliveries WHERE NOT closed ORDER BY id;

-- name: ListOpenDeliveryIDs :many
SELECT id FROM deliveries WHERE NOT closed ORDER BY id;

-- name: InsertDelivery :execrows
INSERT INTO deliveries (id, version, data, closed)
VALUES (sqlc.arg(id), 1, sqlc.arg(data), sqlc.arg(closed))
ON CONFLICT (id) DO NOTHING;

-- Replaces the version just before the given one. A closed record is replaced only by a closed one.

-- name: ReplaceDelivery :execrows
UPDATE deliveries
SET version = sqlc.arg(version), data = sqlc.arg(data), closed = sqlc.arg(closed)
WHERE id = sqlc.arg(id) AND version = sqlc.arg(version) - 1 AND (NOT closed OR sqlc.arg(closed));

-- name: InsertDeliveryOutput :exec
INSERT INTO delivery_outputs (design_id, observation_id, body) VALUES ($1, $2, $3);

-- name: GetDeliveryOutput :one
SELECT body FROM delivery_outputs WHERE design_id = $1 AND observation_id = $2;

-- name: InsertDeliveryHistory :exec
INSERT INTO delivery_history (design_id, version, data) VALUES ($1, $2, $3);

-- name: DeliveryHistory :many
SELECT data FROM delivery_history WHERE design_id = $1 AND version <= $2 ORDER BY version;
