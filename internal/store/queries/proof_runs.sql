-- name: RecoverableProofRuns :many
SELECT * FROM proof_runs WHERE isolation = $1 AND state <> 'retired' ORDER BY work_id;

-- name: LiveProofReservation :one
SELECT * FROM proof_runs WHERE isolation = $1 AND reservation = $2
    AND orrery_internal.reservation_hash(reservation) = orrery_internal.reservation_hash($2::text)
    AND state <> 'retired';

-- name: ProofRunOwners :many
SELECT * FROM proof_run_consumers WHERE work_id = $1 AND generation = $2 AND detached = 0
ORDER BY member, consumer_key;

-- name: ProofRunResults :many
SELECT * FROM proof_run_results WHERE work_id = $1 AND generation = $2 ORDER BY member, observation_id;
