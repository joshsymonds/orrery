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
SELECT seq, kind, payload FROM events WHERE session_id = $1 AND seq > $2
AND kind IN ('engine_turn_ended','engine_interrupt','engine_prompt') ORDER BY seq;

-- name: GoalCursor :one
SELECT COALESCE(max(seq),0)::bigint FROM events WHERE session_id = $1;

-- name: GoalLaunch :one
SELECT payload FROM events WHERE session_id = $1 AND kind = 'engine_added'
ORDER BY seq DESC LIMIT 1;
