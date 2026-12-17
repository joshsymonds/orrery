-- name: InsertFleetCapacityEntry :exec
-- The head trigger compares this successor to the current revision under the write lock.
INSERT INTO fleet_capacity_entries (
    slot, revision, entry_id, ruling_id, intent_id, intent_ruling, receipt_id, receipt_for, due_usec, entry_blob
) VALUES (
    sqlc.arg(slot), CAST(sqlc.arg(expected_revision) AS BIGINT) + 1, sqlc.arg(entry_id),
    sqlc.narg(ruling_id), sqlc.narg(intent_id), sqlc.narg(intent_ruling), sqlc.narg(receipt_id),
    sqlc.narg(receipt_for), sqlc.narg(due_usec), sqlc.arg(entry_blob)
);

-- name: GetFleetCapacityHead :one
SELECT * FROM fleet_capacity_entries WHERE slot = $1 ORDER BY revision DESC LIMIT 1;

-- name: ListFleetCapacityHistory :many
SELECT * FROM fleet_capacity_entries WHERE slot = $1 ORDER BY revision;

-- name: ListFleetCapacityHeads :many
SELECT e.* FROM fleet_capacity_entries e WHERE NOT EXISTS (
    SELECT 1 FROM fleet_capacity_entries n WHERE n.slot = e.slot AND n.revision > e.revision
) ORDER BY e.slot;

-- name: ListFleetCapacityDue :many
SELECT e.* FROM fleet_capacity_entries e WHERE e.due_usec <= $1 AND NOT EXISTS (
    SELECT 1 FROM fleet_capacity_entries n WHERE n.slot = e.slot AND n.revision > e.revision
) ORDER BY e.due_usec, e.slot;

-- name: GetFleetCapacityEntry :one
SELECT * FROM fleet_capacity_entries WHERE entry_id = $1;

-- name: GetFleetCapacityRuling :one
SELECT * FROM fleet_capacity_entries WHERE ruling_id = $1;

-- name: GetFleetCapacityIntent :one
SELECT * FROM fleet_capacity_entries WHERE intent_id = $1;

-- name: GetFleetCapacityReceipt :one
SELECT * FROM fleet_capacity_entries WHERE receipt_for = $1;

-- name: InsertFleetCapacityAccount :exec
INSERT INTO fleet_capacity_accounts (attempt_id, request_id, result_id, wake_id, entry_id) VALUES ($1, $2, $3, $4, $5);

-- name: GetFleetCapacityAccount :one
SELECT * FROM fleet_capacity_accounts WHERE attempt_id = $1;

-- name: ListFleetCapacityAccounts :many
SELECT * FROM fleet_capacity_accounts WHERE entry_id = $1 ORDER BY attempt_id;
