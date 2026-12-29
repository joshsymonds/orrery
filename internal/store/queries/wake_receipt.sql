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
