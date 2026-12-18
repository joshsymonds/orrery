-- name: RegisterProofActivation :exec
INSERT INTO proof_activations (activation_key, change_id, candidate, identity_json, provisional)
VALUES ($1, $2, $3, $4, $5);

-- name: LiveProofActivation :one
SELECT * FROM proof_activations
WHERE activation_key = $1 AND change_id = $2 AND candidate = $3 AND retired_reason IS NULL;

-- name: RetireProofActivation :execrows
UPDATE proof_activations SET retired_reason = sqlc.arg(reason)
WHERE activation_key = sqlc.arg(activation_key) AND retired_reason IS NULL;

-- name: AppendStageProgress :execrows
INSERT INTO proof_stage_progress
(stage_key, activation_key, stage, gate, obligation, revision, disposition, explanation,
 request_id, decision_id, application_id, verdict_id, revalidation_id)
SELECT sqlc.arg(stage_key), activation_key, sqlc.arg(stage), sqlc.arg(gate), sqlc.arg(obligation),
 sqlc.arg(revision), sqlc.arg(disposition), sqlc.arg(explanation),
 sqlc.narg(request_id), sqlc.narg(decision_id), sqlc.narg(application_id),
 sqlc.narg(verdict_id), sqlc.narg(revalidation_id)
FROM proof_activations WHERE proof_activations.activation_key = sqlc.arg(activation_key) AND retired_reason IS NULL;

-- name: StageHistory :many
SELECT * FROM proof_stage_progress WHERE stage_key = $1 ORDER BY obligation, revision;

-- name: CurrentStageProgress :many
SELECT DISTINCT ON (stage_key, obligation) *
FROM proof_stage_progress
WHERE stage_key = ANY(sqlc.arg(keys)::text[])
ORDER BY stage_key, obligation, revision DESC;

-- name: ReleaseCheckIDs :many
SELECT id FROM epic_node_checks WHERE epic = $1 AND path = $2;
