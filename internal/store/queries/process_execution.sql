-- name: InsertProcessExecution :exec
INSERT INTO process_execution (run, readings_pb) VALUES (?, ?);

-- name: GetProcessExecution :one
SELECT readings_pb FROM process_execution WHERE run = ?;
