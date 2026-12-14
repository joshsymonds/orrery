-- name: InsertProofPin :exec
INSERT INTO proof_pins (change_id, version, git_object, sha256, pin_json) VALUES (?, ?, ?, ?, ?);

-- name: GetProofPin :one
SELECT * FROM proof_pins WHERE change_id = ?;

-- name: InsertProofWrite :one
INSERT INTO proof_writes (seq, change_id, write_id, digest, previous, delivery_snapshot)
VALUES ((SELECT COALESCE(MAX(seq), 0) + 1 FROM proof_writes), ?, ?, ?, ?, ?)
RETURNING seq;

-- name: GetProofWrite :one
SELECT * FROM proof_writes WHERE change_id = ? AND write_id = ?;

-- name: LatestProofWrite :one
SELECT * FROM proof_writes WHERE change_id = ? ORDER BY seq DESC LIMIT 1;

-- name: ProofHighWater :one
SELECT CAST(COALESCE(MAX(seq), 0) AS INTEGER) FROM proof_writes;

-- name: InsertProofRecord :exec
INSERT INTO proof_records (id, write_seq, version, kind, request_id, contract, contract_version, plan, requirement, record_pb)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetProofRecord :one
SELECT r.*, w.change_id FROM proof_records r JOIN proof_writes w ON r.write_seq = w.seq
WHERE r.id = ? AND r.write_seq <= sqlc.arg(snapshot);

-- name: PageChangeProofs :many
SELECT r.* FROM proof_records r JOIN proof_writes w ON r.write_seq = w.seq
WHERE w.change_id = ? AND w.seq <= sqlc.arg(snapshot)
  AND (w.seq > sqlc.arg(after_seq) OR (w.seq = sqlc.arg(after_seq) AND r.id > sqlc.arg(after_id)))
ORDER BY w.seq, r.id LIMIT sqlc.arg(page_size);

-- name: PageContractProofs :many
SELECT r.*, w.change_id FROM proof_records r JOIN proof_writes w ON r.write_seq = w.seq
WHERE r.contract = ? AND r.contract_version = ? AND r.plan = ? AND w.seq <= sqlc.arg(snapshot)
  AND (sqlc.arg(requirement) = '' OR r.requirement = sqlc.arg(requirement))
  AND (w.seq > sqlc.arg(after_seq) OR (w.seq = sqlc.arg(after_seq) AND r.id > sqlc.arg(after_id)))
ORDER BY w.seq, r.id LIMIT sqlc.arg(page_size);

-- name: InsertProofLink :exec
INSERT INTO proof_links (id, from_id, to_id, relation) VALUES (?, ?, ?, ?);

-- name: GetProofLink :one
SELECT * FROM proof_links WHERE id = ?;

-- name: OutgoingProofLinks :many
SELECT l.* FROM proof_links l JOIN proof_records r ON l.id = r.id
WHERE l.from_id = ? AND r.write_seq <= sqlc.arg(snapshot) AND l.id > sqlc.arg(after_id)
ORDER BY l.id LIMIT sqlc.arg(page_size);

-- name: IncomingProofLinks :many
SELECT l.* FROM proof_links l JOIN proof_records r ON l.id = r.id
WHERE l.to_id = ? AND r.write_seq <= sqlc.arg(snapshot) AND l.id > sqlc.arg(after_id)
ORDER BY l.id LIMIT sqlc.arg(page_size);

-- name: InsertProofOutput :exec
INSERT INTO proof_outputs (observation_id, run, kind, name) VALUES (?, ?, ?, ?);

-- name: ProofOutputsForRun :many
SELECT * FROM proof_outputs WHERE run = ? ORDER BY observation_id, kind, name;
