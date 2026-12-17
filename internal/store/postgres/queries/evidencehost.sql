-- The host an evidence capture runs on, which migration 00213 adds. InsertEvidenceCapture in queries.sql names no host, so
-- AddCapture sets it in the same write as the insert.

-- name: SetEvidenceCaptureHost :exec
UPDATE evidence_captures SET host = $1 WHERE id = $2;
