-- name: GetConversationSession :one
SELECT * FROM sessions WHERE id = $1 AND kind IN ('engine', 'step', 'service');

-- name: ConversationProjects :many
SELECT id, kind, dir, host, state, changed, seen, started, newest_reply_at, CASE WHEN kind = 'service' THEN latest_reply ELSE '' END::text AS latest_reply
FROM sessions WHERE kind IN ('engine', 'service') ORDER BY id;

-- name: ServiceHistory :many
SELECT e.kind, e.payload, COALESCE(d.data, ''::bytea)::bytea AS refs
FROM events e LEFT JOIN deliveries d ON e.kind = 'engine_block' AND
 d.id = 'thread/' || (orrery_internal.project_json(e.payload) #>> '{messageId}')
WHERE e.session_id = $1 AND e.kind IN ('engine_prompt', 'engine_block') ORDER BY e.seq;

-- name: ServiceSources :many
SELECT id, version FROM deliveries WHERE NOT closed AND (position('/' in id) = 0 OR id LIKE 'shipping/%') ORDER BY id;
