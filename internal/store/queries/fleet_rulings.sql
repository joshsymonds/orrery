-- name: FleetGeneration :one
SELECT generation FROM fleet_ruling_head WHERE singleton = 1;

-- name: AdvanceFleetGeneration :execrows
UPDATE fleet_ruling_head SET generation = generation + 1 WHERE singleton = 1 AND generation = ?;

-- name: InsertFleetQueueEntry :exec
INSERT INTO fleet_queue(request_id, bound_id, diagnostic, arrived_usec, revision, state)
VALUES (?, ?, ?, ?, 1, ?);

-- name: ListFleetQueue :many
SELECT * FROM fleet_queue ORDER BY arrived_usec, request_id;

-- name: AdvanceFleetQueueEntry :execrows
UPDATE fleet_queue SET revision = revision + 1, state = ?, previous_attempt = ?
WHERE request_id = ? AND revision = ?;

-- name: InsertFleetSnapshot :exec
INSERT INTO fleet_snapshots(snapshot_id, generation, taken_usec, board) VALUES (?, ?, ?, ?);

-- name: GetFleetSnapshot :one
SELECT * FROM fleet_snapshots WHERE snapshot_id = ?;

-- name: InsertFleetDecision :exec
INSERT INTO fleet_decisions(decision_id, snapshot_id, decided_usec, actions) VALUES (?, ?, ?, ?);

-- name: ListFleetDecisions :many
SELECT * FROM fleet_decisions ORDER BY decided_usec, decision_id;

-- name: InsertFleetDecisionTarget :exec
INSERT INTO fleet_decision_targets(decision_id, request_id, revision, sequence, latency_usec, ruling_id)
VALUES (?, ?, ?, ?, ?, ?);

-- name: ListFleetDecisionTargets :many
SELECT * FROM fleet_decision_targets WHERE request_id = ? ORDER BY revision;

-- name: InsertFleetReason :exec
INSERT INTO fleet_reasons(reason_id, lane, incident_id, raised_usec, due_usec, detail) VALUES (?, ?, ?, ?, ?, ?);

-- name: PendingFleetReasons :many
SELECT * FROM fleet_reasons WHERE acknowledged_by IS NULL ORDER BY due_usec, reason_id;

-- name: AckFleetReason :execrows
UPDATE fleet_reasons SET acknowledged_by = sqlc.arg(acknowledged_by)
WHERE reason_id = sqlc.arg(reason_id) AND acknowledged_by IS NULL AND sqlc.arg(acknowledged_by) IS NOT NULL;

-- name: InsertFleetWardenHold :exec
INSERT INTO fleet_warden_holds(hold_id, decision_id, scope, reason, look_id) VALUES (?, ?, ?, ?, ?);

-- name: ActiveFleetWardenHolds :many
SELECT * FROM fleet_warden_holds WHERE lifted_by IS NULL ORDER BY hold_id;

-- name: LiftFleetWardenHold :execrows
UPDATE fleet_warden_holds SET lifted_by = sqlc.arg(lifted_by)
WHERE hold_id = sqlc.arg(hold_id) AND lifted_by IS NULL AND sqlc.arg(lifted_by) IS NOT NULL;

-- name: ClaimFleetAttempt :exec
INSERT INTO fleet_attempt_fences(attempt_id, request_id, claim_id, cause, claimed_usec) VALUES (?, ?, ?, ?, ?);

-- name: FinishFleetAttempt :execrows
UPDATE fleet_attempt_fences SET result_id = sqlc.arg(result_id)
WHERE attempt_id = sqlc.arg(attempt_id) AND claim_id = sqlc.arg(claim_id)
  AND result_id IS NULL AND sqlc.arg(result_id) IS NOT NULL;

-- name: ReofferFleetAttempt :execrows
UPDATE fleet_attempt_fences SET reoffered_revision = sqlc.arg(reoffered_revision)
WHERE attempt_id = sqlc.arg(attempt_id) AND result_id = sqlc.arg(result_id)
  AND reoffered_revision IS NULL AND sqlc.arg(reoffered_revision) IS NOT NULL;

-- name: ListFleetAttemptFences :many
SELECT * FROM fleet_attempt_fences ORDER BY claimed_usec, attempt_id;
