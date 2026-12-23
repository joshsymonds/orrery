-- Whether a step's session did any work, read from the blocks it stored: a tool call, or an assistant block that carries
-- no API error. A session whose only assistant blocks carry an error, such as a refused prompt, did no work.

-- name: HasStepWork :one
SELECT CAST((EXISTS (
    SELECT 1 FROM events
    WHERE session_id = sqlc.arg(id) AND kind = 'engine_block'
      AND ((orrery_internal.project_json(payload) #>> '{kind}') = 'tool_call'
           OR ((orrery_internal.project_json(payload) #>> '{role}') = 'assistant' AND COALESCE((orrery_internal.project_json(payload) #>> '{apiError}'), '') = ''))
))::integer AS BIGINT);
