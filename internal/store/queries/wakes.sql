-- Open schedules occupy a key range. Retained receipts live outside it.
-- name: ListOpenWakes :many
WITH cached AS (
    SELECT unnest(sqlc.arg(keys)::text[]) AS key, unnest(sqlc.arg(versions)::bigint[]) AS version
)
SELECT r.key, r.version, CASE WHEN c.version IS NULL THEN r.data END::bytea AS data
FROM scheduling_records r LEFT JOIN cached c USING (key,version)
WHERE r.key >= sqlc.arg(start_key) AND r.key < sqlc.arg(end_key)
ORDER BY r.key;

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
SELECT id, end_value, status, done_value, ended, loop_stage, loop_held, loop_limited, loop_round, checks
FROM steps WHERE caller=sqlc.arg(caller) AND id=ANY(sqlc.arg(ids)::text[])
ORDER BY ended,id;

-- Only during recovery, and only for sessions with missing step marks.
-- Command history has no part in step recovery.
-- name: SettledStepWakes :many
SELECT data FROM scheduling_records
WHERE key LIKE sqlc.arg(prefix)::text || '/%'
AND split_part(key, '/', 4) IN ('wake','digest','recovery');

-- A live step hold is a reference count, not a delivery receipt. It exists
-- only for the duration of selection by one or more pending schedules.
-- name: HoldWakeSteps :exec
INSERT INTO scheduling_records (key, version, data)
SELECT 'held-step/' || unnest(sqlc.arg(ids)::text[]), 1, ''::bytea
ON CONFLICT (key) DO UPDATE SET version=scheduling_records.version+1;

-- name: ReleaseWakeSteps :exec
WITH released AS (
    SELECT 'held-step/' || unnest(sqlc.arg(ids)::text[]) AS key
), removed AS (
    DELETE FROM scheduling_records WHERE key IN (SELECT key FROM released) AND version=1
)
UPDATE scheduling_records SET version=version-1 WHERE key IN (SELECT key FROM released) AND version>1;
