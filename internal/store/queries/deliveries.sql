-- name: GetDelivery :one
SELECT id, version, data, closed FROM deliveries WHERE id = $1;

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

-- name: LatestDesignInstruction :one
-- Only the opener (no sender) and subsequent owner messages carry intent.
-- A later interrupt or canceled instruction must not expose an older grant.
SELECT e.seq, e.payload, e.kind, CAST(COALESCE((
    SELECT state FROM prompt_states WHERE session_id = e.session_id AND write_id = e.write_id
    ORDER BY seq DESC LIMIT 1
), '') AS TEXT) AS state
FROM events e
WHERE e.session_id = $1 AND (e.kind = 'engine_interrupt' OR
    (e.kind = 'engine_prompt' AND COALESCE(vada_internal.project_json(e.payload) #>> '{sender}', '') IN ('', 'owner')))
ORDER BY e.seq DESC LIMIT 1;

-- name: DesignOwnerWords :many
-- Prior words can inform independent acceptance but can never authorize work.
SELECT e.payload, CAST(COALESCE((
    SELECT state FROM prompt_states WHERE session_id = e.session_id AND write_id = e.write_id
    ORDER BY seq DESC LIMIT 1
), '') AS TEXT) AS state
FROM events e
WHERE e.session_id = $1 AND e.seq <= $2 AND e.kind = 'engine_prompt'
  AND COALESCE(vada_internal.project_json(e.payload) #>> '{sender}', '') IN ('', 'owner')
ORDER BY e.seq;

-- name: HandoffSessions :many
-- Only conversation identity and title participate in a Director transfer.
SELECT id, title FROM sessions WHERE kind = 'engine' AND host = $1 AND dir = $2 ORDER BY id;
