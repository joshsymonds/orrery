-- name: WakeReceipt :one
-- The first decision's event cursor bounds the payloads to inspect. Probe
-- prompt_states by write only for matching events. A step's turn result
-- can name the write before any lifecycle report arrives.
SELECT COALESCE(bool_or(COALESCE(latest.state, '') NOT IN ('canceled', 'discarded')), false)::boolean AS sent,
       COALESCE(bool_or(latest.started OR (p.write_id <> '' AND EXISTS (
           SELECT 1 FROM events t
           WHERE t.session_id = p.session_id AND t.seq > p.seq AND t.kind = 'engine_turn_ended'
             AND jsonb_exists(t.answered::jsonb, p.write_id)
       ))), false)::boolean AS started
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
-- Read the caller's prompts once, outside the writer. Only matching event
-- writes need a state check before their lost marks can be restored.
SELECT (orrery_internal.project_json(p.payload)->>'promptId')::text AS prompt_id, p.write_id, p.seq
FROM events AS p
WHERE p.session_id = sqlc.arg(session_id) AND p.seq > 0 AND p.kind = 'engine_prompt'
  AND orrery_internal.project_json(p.payload)->>'promptId' = ANY(sqlc.arg(prompts)::text[])
  AND orrery_internal.project_json(p.payload)->>'sender' = 'event';

-- name: MarkPriorStepWrites :many
-- Check state and mark in the same transaction so a concurrent discard
-- either prevents the mark or removes it. Check explicit answers as a
-- batch only for writes that would otherwise be considered lost.
WITH writes AS (
    SELECT unnest(sqlc.arg(prompts)::text[]) AS prompt_id, unnest(sqlc.arg(writes)::text[]) AS write_id,
           unnest(sqlc.arg(seqs)::bigint[]) AS seq
), answers AS (
    SELECT t.seq, json_array_elements_text(t.answered::json) AS write_id
    FROM events t
    WHERE t.session_id = sqlc.arg(session_id) AND t.kind = 'engine_turn_ended'
      AND t.seq > (SELECT min(w.seq) FROM writes w)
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
       OR w.prompt_id IN (
           SELECT p.prompt_id FROM writes p JOIN answers a ON a.write_id = p.write_id AND a.seq > p.seq
           WHERE p.write_id <> ''
       )
), marked AS (
    INSERT INTO caller_events(event, session, at)
    SELECT prompt_id, sqlc.arg(session_id), sqlc.arg(at) FROM sent
    ON CONFLICT DO NOTHING
)
SELECT prompt_id::text FROM sent;
