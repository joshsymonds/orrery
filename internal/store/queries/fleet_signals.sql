-- name: InsertSignalRequest :exec
INSERT INTO signal_requests (request_id, project, requester, workload, environment, arrived_usec, request_pb)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: InsertSignalWorkKey :exec
INSERT INTO signal_work_keys (repository, work_kind, work_id, request_id) VALUES ($1, $2, $3, $4);

-- name: GetSignalWorkRequest :one
SELECT r.* FROM signal_work_keys k JOIN signal_requests r USING (request_id)
WHERE k.repository = $1 AND k.work_kind = $2 AND k.work_id = $3;

-- name: GetSignalRequest :one
SELECT * FROM signal_requests WHERE request_id = $1;

-- name: InsertSignalAttempt :exec
INSERT INTO signal_attempts (attempt_id, request_id, attempt_no, grant_id, started_usec) VALUES ($1, $2, $3, $4, $5);

-- name: CompleteSignalAttempt :execrows
UPDATE signal_attempts SET completed_usec = $1, feedback_pb = $2
WHERE attempt_id = $3 AND request_id = $4 AND completed_usec IS NULL;

-- name: GetSignalAttempt :one
SELECT * FROM signal_attempts WHERE attempt_id = $1;

-- name: ListSignalGrant :many
SELECT * FROM signal_attempts WHERE grant_id = $1 ORDER BY attempt_id;

-- name: ListSignalAttempts :many
SELECT * FROM signal_attempts WHERE request_id = $1 ORDER BY attempt_no;

-- name: ListSignalRequester :many
SELECT * FROM signal_requests WHERE project = sqlc.arg(project) AND requester = sqlc.arg(requester)
AND (arrived_usec, request_id) < (sqlc.arg(before_usec), CAST(sqlc.arg(before_id) AS TEXT))
ORDER BY arrived_usec DESC, request_id DESC LIMIT sqlc.arg(page_size)::bigint;

-- name: ListSignalComparable :many
SELECT * FROM signal_requests WHERE project = sqlc.arg(project) AND workload = sqlc.arg(workload) AND environment = sqlc.arg(environment)
AND (arrived_usec, request_id) < (sqlc.arg(before_usec), CAST(sqlc.arg(before_id) AS TEXT))
ORDER BY arrived_usec DESC, request_id DESC LIMIT sqlc.arg(page_size)::bigint;

-- name: InsertSignalSample :exec
INSERT INTO signal_samples (sample_id, machine_id, incarnation, boot_id, source, observed_usec, received_usec, health_id, sample_pb)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: PruneHostHealthSamples :exec
DELETE FROM signal_samples WHERE health_id IN (SELECT id FROM host_health WHERE received < $1);

-- name: GetSignalSample :one
SELECT * FROM signal_samples WHERE sample_id = $1;

-- name: ListSignalWindow :many
SELECT s.*, h.health FROM signal_samples s LEFT JOIN host_health h ON h.id = s.health_id
WHERE s.machine_id = $1 AND s.incarnation = $2 AND s.received_usec >= $3 AND s.received_usec <= $4
ORDER BY s.received_usec, s.sample_id;

-- name: PreviousSignalSample :one
SELECT s.*, h.health FROM signal_samples s LEFT JOIN host_health h ON h.id = s.health_id
WHERE s.machine_id = $1 AND s.incarnation = $2 AND s.boot_id = $3 AND s.source = $4 AND s.observed_usec < $5
ORDER BY s.observed_usec DESC, s.sample_id DESC LIMIT 1;
