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

-- Read the checked outcome, omitting the result and accumulated check details.
-- name: WakeSteps :many
SELECT id, end_value, status, ended, loop_stage, loop_held, loop_limited,
       COALESCE(convert_from(clock.data, 'UTF8')::bigint, -1)::bigint AS millis,
       g.data AS child_goal
FROM steps LEFT JOIN scheduling_records clock ON clock.key = 'step-clock/' || steps.id
LEFT JOIN goals g ON sqlc.arg(watch_blockers)::boolean AND g.session_id = steps.id
    AND NOT steps.loop_held AND NOT steps.loop_limited
    AND (steps.end_value IN ('', 'failed') OR (steps.end_value = 'returned' AND steps.status <> 'blocked'))
WHERE caller=sqlc.arg(caller) AND id=ANY(sqlc.arg(ids)::text[])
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

-- Only startup receipt repair can see through another wait's live hold.
-- name: MissingStepMarks :many
SELECT p.caller, p.id FROM pending_steps p JOIN sessions s ON s.id = p.caller
WHERE p.end_value <> '' AND s.kind IN ('engine', 'step')
UNION
-- A later discard can remove an ordinary mark that currently hides the
-- step from pending_steps. Rebuild its independent proof before replay.
SELECT p.caller, p.id
FROM events e
JOIN sessions s ON s.id = e.session_id AND s.kind IN ('engine', 'step')
JOIN steps p ON p.caller = e.session_id
    AND 'step:' || p.id = orrery_internal.project_json(e.payload)->>'promptId'
WHERE p.end_value <> '' AND e.kind = 'engine_prompt' AND e.write_id <> ''
  AND orrery_internal.project_json(e.payload)->>'sender' = 'event'
  AND NOT EXISTS (SELECT 1 FROM caller_events m
                  WHERE m.session = p.caller AND m.event = 'aggregate/step:' || p.id)
  AND NOT EXISTS (SELECT 1 FROM prompt_states ps
                  WHERE ps.session_id = e.session_id AND ps.write_id = e.write_id
                    AND ps.state <> 'queued');
