-- name: ServiceEventsAfter :many
SELECT e.* FROM events e JOIN sessions s ON s.id = e.session_id
WHERE s.kind = 'service' AND e.session_id = ANY(sqlc.arg(ids)::text[]) AND e.seq > sqlc.arg(cursor_seq)
ORDER BY e.seq LIMIT sqlc.arg('limit')::bigint;

-- name: ServiceEventsBefore :many
SELECT e.* FROM events e JOIN sessions s ON s.id = e.session_id
WHERE s.kind = 'service' AND e.session_id = ANY(sqlc.arg(ids)::text[]) AND e.seq < sqlc.arg(cursor_seq)
ORDER BY e.seq DESC LIMIT sqlc.arg('limit')::bigint;

-- name: OtherShipperHistory :one
SELECT EXISTS (
    SELECT FROM sessions s
    WHERE s.kind = 'service' AND s.id <> sqlc.arg(target) AND s.id <> sqlc.arg(scheduler)
      AND EXISTS (
          SELECT FROM events e WHERE e.session_id = s.id AND e.seq <= sqlc.arg(cursor_seq)
          AND e.kind IN ('engine_prompt', 'engine_block')
      )
)::boolean AS possible;
