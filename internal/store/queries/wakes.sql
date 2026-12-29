-- Open schedules occupy a key range. Retained receipts live outside it.
-- name: ListOpenWakes :many
SELECT key, version, data FROM scheduling_records
WHERE key >= 'wake/' AND key < 'wake0' AND key LIKE 'wake/%'
ORDER BY key;

-- name: FinishWake :execrows
UPDATE scheduling_records SET key = 'settled/' || key
WHERE key = $1 AND version = $2;

-- name: MarkWakeResults :exec
INSERT INTO caller_events(event,session,at)
SELECT unnest(sqlc.arg(refs)::text[]), sqlc.arg(session), sqlc.arg(at)
ON CONFLICT DO NOTHING;

-- name: WakePromptStarted :one
SELECT EXISTS (
 SELECT 1 FROM events p JOIN prompt_states s
 ON s.session_id=p.session_id AND s.write_id=p.write_id
 WHERE p.session_id=sqlc.arg(session_id) AND p.kind='engine_prompt'
 AND s.state IN ('started','completed')
 AND orrery_internal.project_json(p.payload)->>'promptId'=sqlc.arg(prompt_id)
 AND orrery_internal.project_json(p.payload)->>'sender'='event'
);

-- Read the checked outcome, never the (possibly very large) step result.
-- name: WakeSteps :many
SELECT id, end_value, status, done_value, ended, loop_held, loop_limited, loop_round, checks
FROM steps WHERE caller=sqlc.arg(caller) AND id=ANY(sqlc.arg(ids)::text[])
ORDER BY ended,id;

-- Only during recovery, and only for sessions with missing step marks.
-- Command history has no part in step recovery.
-- name: SettledStepWakes :many
SELECT data FROM scheduling_records
WHERE key LIKE sqlc.arg(prefix)::text || '/%'
AND split_part(key, '/', 4) IN ('wake','digest','recovery');
