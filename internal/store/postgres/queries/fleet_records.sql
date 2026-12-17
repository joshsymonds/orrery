-- name: InsertFleetRequest :exec
INSERT INTO fleet_requests (request_id, arrived_usec, request_pb) VALUES ($1, $2, $3);

-- name: GetFleetRequest :one
SELECT * FROM fleet_requests WHERE request_id = $1;

-- name: ListFleetRequestsForReclaim :many
SELECT * FROM fleet_requests ORDER BY arrived_usec, request_id;

-- name: InsertFleetWorkPin :exec
INSERT INTO fleet_work_pins (repository, work_kind, work_id, request_id) VALUES ($1, $2, $3, $4);

-- name: GetFleetPinnedRequest :one
SELECT fleet_requests.* FROM fleet_work_pins
JOIN fleet_requests USING (request_id)
WHERE repository = $1 AND work_kind = $2 AND work_id = $3;

-- name: ListFleetWorkPins :many
SELECT * FROM fleet_work_pins WHERE request_id = $1 ORDER BY repository, work_kind, work_id;

-- name: InsertFleetRecord :exec
INSERT INTO fleet_records (record_id, request_id, sequence, body_tag, supersedes, record_pb)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetFleetRecord :one
SELECT * FROM fleet_records WHERE record_id = $1;

-- name: ListFleetRecords :many
SELECT * FROM fleet_records WHERE request_id = $1 ORDER BY sequence;

-- name: GetFleetSuccessor :one
SELECT * FROM fleet_records WHERE supersedes = $1;
