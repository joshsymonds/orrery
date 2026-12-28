-- name: ServiceEventsAfter :many
SELECT e.* FROM events e JOIN sessions s ON s.id = e.session_id
WHERE s.kind = 'service' AND e.session_id = ANY(sqlc.arg(ids)::text[]) AND e.seq > sqlc.arg(cursor_seq)
ORDER BY e.seq LIMIT sqlc.arg('limit')::bigint;

-- name: ServiceEventsBefore :many
SELECT e.* FROM events e JOIN sessions s ON s.id = e.session_id
WHERE s.kind = 'service' AND e.session_id = ANY(sqlc.arg(ids)::text[]) AND e.seq < sqlc.arg(cursor_seq)
ORDER BY e.seq DESC LIMIT sqlc.arg('limit')::bigint;
