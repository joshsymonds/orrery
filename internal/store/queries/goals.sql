-- name: GetGoal :one
SELECT data FROM goals WHERE session_id = $1;

-- name: GoalSnapshots :many
SELECT session_id, data FROM goals WHERE session_id = ANY(sqlc.arg(ids)::text[]);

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

-- name: GoalInstructionWrite :one
SELECT write_id FROM events
WHERE session_id = $1 AND seq = $2 AND kind = 'engine_prompt' AND write_id <> '';

-- name: GoalTurnWrites :many
-- Bootstrap only. A queued write can survive a different answer and a
-- relaunch. Keep unresolved writes, regardless of their original position.
WITH established AS (
    SELECT v.seq, orrery_internal.project_json(v.payload) #>> '{fields,goalLaunch}' AS launch
    FROM events v
    WHERE v.session_id = sqlc.arg(session_id) AND v.kind = 'engine_changed'
      AND orrery_internal.project_json(v.payload) #>> '{fields,goalRevision}' = sqlc.arg(revision)::text
    ORDER BY v.seq LIMIT 1
), answered_writes AS (
    SELECT json_array_elements_text(t.answered::json) AS write_id FROM events t
    WHERE t.session_id = sqlc.arg(session_id) AND t.kind = 'engine_turn_ended'
      AND t.seq < (SELECT seq FROM established)
), pending AS (
    SELECT e.write_id, e.seq, e.payload FROM events e
    WHERE e.session_id = sqlc.arg(session_id) AND e.kind = 'engine_prompt'
      AND e.seq < (SELECT seq FROM established) AND e.write_id <> ''
      AND e.seq > COALESCE((SELECT max(t.seq) FROM events t
           WHERE t.session_id = sqlc.arg(session_id) AND t.kind = 'engine_turn_ended'
             AND t.answered IS NULL AND t.seq < (SELECT seq FROM established)), 0)
      AND NOT EXISTS (SELECT 1 FROM answered_writes a WHERE a.write_id = e.write_id)
)
SELECT s.seq, COALESCE(p.seq, 0)::bigint AS prompt_seq, (s.launch IS NULL)::boolean AS unmarked,
       COALESCE(p.write_id, '')::text AS write_id,
       COALESCE(s.launch IS DISTINCT FROM 'false' AND sqlc.arg(revision)::text = '1'
           AND p.seq = (SELECT min(seq) FROM pending)
           AND COALESCE(orrery_internal.project_json(p.payload)->>'sender', '') = '', false)::boolean AS opening
FROM established s LEFT JOIN pending p ON true ORDER BY p.seq;

-- name: GoalTurnDelta :many
-- States can change without an event. Refresh unresolved writes by key
-- alongside the new events, using one database snapshot for both.
WITH changes AS (
    SELECT 0::bigint AS seq, unnest(sqlc.arg(pending)::text[]) AS write_id,
           NULL::text AS answered, ''::text AS sender, ''::text AS prompt_id
    UNION ALL
    SELECT e.seq, e.write_id, e.answered,
           CASE WHEN e.kind = 'engine_prompt' THEN COALESCE(orrery_internal.project_json(e.payload)->>'sender', '') ELSE '' END,
           CASE WHEN e.kind = 'engine_prompt' THEN COALESCE(orrery_internal.project_json(e.payload)->>'promptId', '') ELSE '' END
    FROM events e
    WHERE e.session_id = sqlc.arg(session_id) AND e.seq > sqlc.arg(after_seq)
      AND e.kind IN ('engine_prompt', 'engine_turn_ended')
    UNION ALL
    (SELECT e.seq, '', NULL, '', '' FROM events e
     WHERE e.session_id = sqlc.arg(session_id) AND e.seq > sqlc.arg(after_seq)
     ORDER BY e.seq DESC LIMIT 1)
)
SELECT c.seq, c.write_id::text AS write_id, c.answered, c.sender, c.prompt_id,
       s.prompts_from, (s.consumed IS NOT NULL)::boolean AS tracked,
       (c.write_id IN (SELECT value FROM json_array_elements_text(s.carried::json) AS item(value)))::boolean AS carried,
       COALESCE((SELECT p.state FROM prompt_states p
                 WHERE p.session_id = sqlc.arg(session_id) AND p.write_id = c.write_id
                 ORDER BY p.seq DESC LIMIT 1), '')::text AS state
FROM changes c JOIN sessions s ON s.id = sqlc.arg(session_id) ORDER BY c.seq;
