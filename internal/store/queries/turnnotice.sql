-- name: NoticePrompts :many
-- Held and followed turn ends leave the session working. Their answers
-- belong to the same notice as the end that finally leaves it done.
WITH latest AS (
    SELECT t.seq FROM events t
    WHERE t.session_id = sqlc.arg(id) AND t.kind = 'engine_turn_ended'
    ORDER BY t.seq DESC LIMIT 1
), boundary AS (
    SELECT e.seq FROM events e
    WHERE e.session_id = sqlc.arg(id) AND e.seq < (SELECT seq FROM latest)
      AND e.kind = 'engine_changed'
      AND (orrery_internal.project_json(e.payload) #>> '{fields,state}')
          IN ('done', 'stopped', 'interrupted', 'failed', 'lost')
    ORDER BY e.seq DESC LIMIT 1
), answers AS (
    SELECT t.seq, json_array_elements_text(t.answered::json) AS write_id
    FROM events t WHERE t.session_id = sqlc.arg(id) AND t.kind = 'engine_turn_ended'
      AND t.seq > COALESCE((SELECT seq FROM boundary), 0)
)
SELECT CAST(COALESCE(orrery_internal.project_json(p.payload) #>> '{sender}', '') AS text) AS sender,
       CAST(COALESCE(orrery_internal.project_json(p.payload) #>> '{promptId}', '') AS text) AS prompt_id,
       a.seq AS turn_seq
FROM answers a LEFT JOIN events p
  ON p.session_id = sqlc.arg(id) AND p.kind = 'engine_prompt'
 AND p.seq > COALESCE((SELECT seq FROM boundary), 0)
 AND p.seq < a.seq AND p.write_id = a.write_id
ORDER BY a.seq DESC;

-- name: DeferredReply :one
-- When an internal turn follows an owner reply, show the owner that reply.
SELECT CAST(orrery_internal.project_json(b.payload) #>> '{text}' AS text)
FROM events b WHERE b.session_id = sqlc.arg(id) AND b.seq < sqlc.arg(turn_seq)
  AND b.seq > COALESCE((SELECT t.seq FROM events t
    WHERE t.session_id = sqlc.arg(id) AND t.kind = 'engine_turn_ended'
      AND t.seq < sqlc.arg(turn_seq) ORDER BY t.seq DESC LIMIT 1), 0)
  AND b.kind = 'engine_block'
  AND (orrery_internal.project_json(b.payload) #>> '{role}') = 'assistant'
  AND (orrery_internal.project_json(b.payload) #>> '{kind}') = 'text'
  AND (orrery_internal.project_json(b.payload) #>> '{parentToolUseId}') = ''
ORDER BY b.seq DESC LIMIT 1;
