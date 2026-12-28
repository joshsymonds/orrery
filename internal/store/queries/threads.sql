-- name: GetConversationSession :one
SELECT * FROM sessions WHERE id = $1 AND kind IN ('engine', 'step', 'service');

-- name: ConversationProjects :many
SELECT id, kind, dir, host, state, changed, seen, started, newest_reply_at, CASE WHEN kind = 'service' THEN latest_reply ELSE '' END::text AS latest_reply,
 CASE WHEN kind = 'service' THEN COALESCE((
   SELECT seq FROM events WHERE session_id = sessions.id AND kind = 'engine_block'
   ORDER BY seq DESC LIMIT 1
 ), 0) ELSE 0 END::bigint AS reply_seq
FROM sessions WHERE kind IN ('engine', 'service') AND (sqlc.arg(session_id)::text = '' OR id = sqlc.arg(session_id)
 OR (sqlc.arg(services)::boolean AND kind = 'service')) ORDER BY id;

-- name: HostConversationDirs :many
SELECT dir, id FROM sessions WHERE kind IN ('engine','service') AND host = $1 AND dir <> '' ORDER BY dir, id;

-- name: ServiceHistory :many
SELECT e.kind, e.payload, COALESCE(d.data, ''::bytea)::bytea AS refs
FROM (
 SELECT seq, kind, payload FROM events
 WHERE session_id = $1 AND kind IN ('engine_prompt', 'engine_block')
 ORDER BY seq DESC LIMIT NULLIF(sqlc.arg(event_count)::bigint, 0)
) e LEFT JOIN deliveries d ON e.kind = 'engine_block' AND
 d.id = 'thread/' || (orrery_internal.project_json(e.payload) #>> '{messageId}')
ORDER BY e.seq;

-- name: ServiceSources :many
SELECT id, version, closed FROM deliveries WHERE position('/' in id) = 0 OR (NOT closed AND id LIKE 'shipping/%') ORDER BY id;

-- name: PendingScheduleProjects :many
SELECT DISTINCT project_host, project_dir FROM project_schedules
WHERE project_dir <> '' AND NOT orrery_internal.schedule_ended(data)
ORDER BY project_host, project_dir;
