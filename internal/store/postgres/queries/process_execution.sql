-- name: InsertProcessExecution :exec
INSERT INTO process_execution (run, readings_pb) VALUES ($1, $2);

-- name: GetProcessExecution :one
SELECT readings_pb FROM process_execution WHERE run = $1;
