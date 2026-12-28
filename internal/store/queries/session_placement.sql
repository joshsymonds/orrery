-- name: LatestPlacement :one
SELECT seq, payload FROM events WHERE session_id = $1 AND kind = 'session_placement' ORDER BY seq DESC LIMIT 1;

-- name: CurrentPlacements :many
SELECT DISTINCT ON (events.session_id) events.session_id, events.seq, events.payload
FROM events JOIN sessions ON sessions.id = events.session_id
WHERE events.kind = 'session_placement' AND sessions.kind = 'engine'
ORDER BY events.session_id, events.seq DESC;

-- name: SwitchSession :execrows
UPDATE sessions SET host = $2, dir = $3, harness = $4, model = $5, effort = $6,
claude_session = CASE WHEN sqlc.arg(keep_native)::boolean THEN claude_session ELSE '' END,
native_thread = CASE WHEN sqlc.arg(keep_native)::boolean THEN native_thread ELSE '' END, replay_from = 0, turn_output = '', carried = '[]',
prompts_from = (SELECT COALESCE(MAX(seq), 0) FROM events)
WHERE id = $1 AND kind = 'engine' AND consumed IS NULL
AND host = sqlc.arg(source_host) AND dir = sqlc.arg(source_dir)
AND state NOT IN ('working', 'waiting') AND NOT held AND NOT background AND question = '';

-- name: PlacementHistory :many
SELECT seq, kind, payload FROM events WHERE session_id = $1 AND (seq < $2 OR $2 = 0)
AND kind LIKE 'engine_%' ORDER BY seq DESC LIMIT $3;

-- name: PlacementContext :one
SELECT first_prompt_text, conversation_summary, latest_reply FROM sessions WHERE id = $1;

-- name: SetPlacementReason :exec
INSERT INTO session_placement_reasons (session_id, reason) VALUES ($1, $2)
ON CONFLICT (session_id) DO UPDATE SET reason = excluded.reason;
