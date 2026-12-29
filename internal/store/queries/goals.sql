-- name: GetGoal :one
SELECT data FROM goals WHERE session_id = $1;

-- name: GoalSessions :many
SELECT session_id FROM goals WHERE active OR sqlc.arg(include_all)::boolean ORDER BY session_id;

-- name: CreateGoal :execrows
INSERT INTO goals (session_id, version, active, data) VALUES ($1, 1, $2, $3)
ON CONFLICT DO NOTHING;

-- name: SaveGoal :execrows
UPDATE goals SET version = sqlc.arg(version), data = sqlc.arg(data), active = sqlc.arg(active)
WHERE session_id = sqlc.arg(session_id) AND version = sqlc.arg(version) - 1;

-- name: GoalEvents :many
SELECT seq, kind, payload, write_id, answered FROM events WHERE session_id = $1 AND seq > $2
AND kind IN ('engine_turn_ended','engine_interrupt','engine_prompt') ORDER BY seq;

-- name: GoalCursor :one
SELECT COALESCE(max(seq),0)::bigint FROM events WHERE session_id = $1;

-- name: GoalLaunch :one
SELECT payload FROM events WHERE session_id = $1 AND kind = 'engine_added'
ORDER BY seq DESC LIMIT 1;

-- name: GoalTurnWrites :many
-- A Goal can start with its opening prompt or during an existing turn.
-- The first saved revision of this identity is the durable boundary in
-- either case. Only return write metadata, never historical prompt text.
WITH established AS (
    SELECT seq FROM events
    WHERE session_id = sqlc.arg(session_id) AND kind = 'engine_changed'
      AND orrery_internal.project_json(payload) #>> '{fields,goalRevision}' = sqlc.arg(revision)::text
    ORDER BY seq LIMIT 1
)
SELECT e.write_id, e.answered,
       COALESCE(orrery_internal.project_json(e.payload) #>> '{sender}', '')::text AS sender,
       COALESCE(orrery_internal.project_json(e.payload) #>> '{promptId}', '')::text AS prompt_id,
       COALESCE(e.seq < (SELECT seq FROM established), false)::boolean AS opening,
       COALESCE((SELECT p.state FROM prompt_states p
                 WHERE p.session_id = e.session_id AND p.write_id = e.write_id
                 ORDER BY p.seq DESC LIMIT 1), '')::text AS state
FROM events e
WHERE e.session_id = sqlc.arg(session_id) AND e.kind IN ('engine_prompt', 'engine_turn_ended')
  AND e.seq > COALESCE((SELECT max(t.seq) FROM events t WHERE t.session_id = sqlc.arg(session_id)
                       AND t.kind = 'engine_turn_ended' AND t.seq < (SELECT seq FROM established)), 0)
ORDER BY e.seq;
