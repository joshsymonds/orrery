-- name: WakeReceipt :one
-- The first decision's event cursor bounds the payloads to inspect. Probe
-- prompt_states by write only for matching events. A step can have no state.
SELECT COALESCE(bool_or(COALESCE(latest.state, '') NOT IN ('canceled', 'discarded')), false)::boolean AS sent,
       COALESCE(bool_or(latest.started), false)::boolean AS started
FROM events AS p
LEFT JOIN LATERAL (
    SELECT s.state, bool_or(s.state IN ('started', 'completed')) OVER () AS started
    FROM prompt_states AS s
    WHERE s.session_id = p.session_id AND s.write_id = p.write_id
    ORDER BY s.seq DESC LIMIT 1
) AS latest ON true
WHERE p.session_id = sqlc.arg(session_id) AND p.seq > sqlc.arg(after_seq)
  AND p.kind = 'engine_prompt'
  AND orrery_internal.project_json(p.payload)->>'promptId' = sqlc.arg(prompt_id)
  AND orrery_internal.project_json(p.payload)->>'sender' = 'event';

-- name: PromptWriteBy :one
SELECT p.write_id, (orrery_internal.project_json(p.payload)->>'text')::text AS text
FROM events AS p
WHERE p.session_id = sqlc.arg(session_id) AND p.kind = 'engine_prompt'
  AND orrery_internal.project_json(p.payload)->>'promptId' = sqlc.arg(prompt_id)
  AND COALESCE(orrery_internal.project_json(p.payload)->>'sender', '') = sqlc.arg(sender)::text
ORDER BY p.seq LIMIT 1;

-- name: PriorStepWrites :many
-- Read the caller's history once, outside the writer. Only matching event
-- writes need a state check before their lost marks can be restored.
SELECT (orrery_internal.project_json(p.payload)->>'promptId')::text AS prompt_id, p.write_id
FROM events AS p
WHERE p.session_id = sqlc.arg(session_id) AND p.seq > 0 AND p.kind = 'engine_prompt'
  AND orrery_internal.project_json(p.payload)->>'promptId' = ANY(sqlc.arg(prompts)::text[])
  AND orrery_internal.project_json(p.payload)->>'sender' = 'event';

-- name: MarkPriorStepWrites :many
-- Check state and mark in the same transaction so a concurrent discard
-- either prevents the mark or removes it. Match WakeReceipt across retries.
WITH writes AS (
    SELECT unnest(sqlc.arg(prompts)::text[]) AS prompt_id, unnest(sqlc.arg(writes)::text[]) AS write_id
), sent AS (
    SELECT DISTINCT w.prompt_id
    FROM writes w
    LEFT JOIN LATERAL (
        SELECT s.state, bool_or(s.state IN ('started', 'completed')) OVER () AS started
        FROM prompt_states AS s
        WHERE s.session_id = sqlc.arg(session_id) AND s.write_id = w.write_id
        ORDER BY s.seq DESC LIMIT 1
    ) AS latest ON true
    WHERE COALESCE(latest.state, '') NOT IN ('canceled', 'discarded') OR latest.started
), marked AS (
    INSERT INTO caller_events(event, session, at)
    SELECT prompt_id, sqlc.arg(session_id), sqlc.arg(at) FROM sent
    ON CONFLICT DO NOTHING
)
SELECT prompt_id::text FROM sent;
