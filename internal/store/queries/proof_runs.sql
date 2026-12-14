-- name: RecoverableProofRuns :many
SELECT * FROM proof_runs WHERE isolation = ? AND state <> 'retired' ORDER BY work_id;

-- name: LiveProofReservation :one
SELECT * FROM proof_runs WHERE isolation = ? AND reservation = ? AND state <> 'retired';

-- name: ProofRunOwners :many
SELECT * FROM proof_run_consumers WHERE work_id = ? AND generation = ? AND detached = 0
ORDER BY member, consumer_key;

-- name: ProofRunResults :many
SELECT * FROM proof_run_results WHERE work_id = ? AND generation = ? ORDER BY member, observation_id;
