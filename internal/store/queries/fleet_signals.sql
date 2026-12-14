-- name: InsertSignalRequest :exec
INSERT INTO signal_requests (request_id, project, requester, workload, environment, arrived_usec, request_pb)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: InsertSignalWorkKey :exec
INSERT INTO signal_work_keys (repository, work_kind, work_id, request_id) VALUES (?, ?, ?, ?);

-- name: GetSignalWorkRequest :one
SELECT r.* FROM signal_work_keys k JOIN signal_requests r USING (request_id)
WHERE k.repository = ? AND k.work_kind = ? AND k.work_id = ?;

-- name: GetSignalRequest :one
SELECT * FROM signal_requests WHERE request_id = ?;

-- name: InsertSignalAttempt :exec
INSERT INTO signal_attempts (attempt_id, request_id, attempt_no, grant_id, started_usec) VALUES (?, ?, ?, ?, ?);

-- name: CompleteSignalAttempt :execrows
UPDATE signal_attempts SET completed_usec = ?, feedback_pb = ?
WHERE attempt_id = ? AND request_id = ? AND completed_usec IS NULL;

-- name: GetSignalAttempt :one
SELECT * FROM signal_attempts WHERE attempt_id = ?;

-- name: ListSignalGrant :many
SELECT * FROM signal_attempts WHERE grant_id = ? ORDER BY attempt_id;

-- name: ListSignalAttempts :many
SELECT * FROM signal_attempts WHERE request_id = ? ORDER BY attempt_no;

-- name: ListSignalRequester :many
SELECT * FROM signal_requests WHERE project = sqlc.arg(project) AND requester = sqlc.arg(requester)
AND (arrived_usec, request_id) < (sqlc.arg(before_usec), CAST(sqlc.arg(before_id) AS TEXT))
ORDER BY arrived_usec DESC, request_id DESC LIMIT sqlc.arg(page_size);

-- name: ListSignalComparable :many
SELECT * FROM signal_requests WHERE project = sqlc.arg(project) AND workload = sqlc.arg(workload) AND environment = sqlc.arg(environment)
AND (arrived_usec, request_id) < (sqlc.arg(before_usec), CAST(sqlc.arg(before_id) AS TEXT))
ORDER BY arrived_usec DESC, request_id DESC LIMIT sqlc.arg(page_size);

-- name: InsertSignalSample :exec
INSERT INTO signal_samples (sample_id, machine_id, incarnation, boot_id, source, observed_usec, received_usec, health_id, sample_pb)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: PruneHostHealthSamples :exec
DELETE FROM signal_samples WHERE health_id IN (SELECT id FROM host_health WHERE received < ?);

-- name: GetSignalSample :one
SELECT * FROM signal_samples WHERE sample_id = ?;

-- name: ListSignalWindow :many
SELECT s.*, h.health FROM signal_samples s LEFT JOIN host_health h ON h.id = s.health_id
WHERE s.machine_id = ? AND s.incarnation = ? AND s.received_usec >= ? AND s.received_usec <= ?
ORDER BY s.received_usec, s.sample_id;

-- name: PreviousSignalSample :one
SELECT s.*, h.health FROM signal_samples s LEFT JOIN host_health h ON h.id = s.health_id
WHERE s.machine_id = ? AND s.incarnation = ? AND s.boot_id = ? AND s.source = ? AND s.observed_usec < ?
ORDER BY s.observed_usec DESC, s.sample_id DESC LIMIT 1;
