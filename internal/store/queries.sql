-- name: GetSession :one
SELECT * FROM sessions WHERE id = $1;

-- name: ListSessions :many
SELECT * FROM sessions WHERE kind = '' ORDER BY id;

-- name: ListServerSessions :many
SELECT * FROM sessions WHERE host = sqlc.arg(host) AND server = sqlc.arg(server) AND kind = '' ORDER BY id;

-- name: ListHostSessions :many
SELECT * FROM sessions WHERE host = $1 AND kind = '' ORDER BY id;

-- name: InsertSession :exec
INSERT INTO sessions (id, server, pane, host, started) VALUES ($1, $2, $3, $4, $5);

-- name: UpdateSessionFields :exec
UPDATE sessions
SET state = $1, changed = $2, seen = $3, question = $4, summary = $5,
    label = $6, context = $7, tool = $8, claude_session = $9, transcript = $10,
    conversation_summary = $11, dir = $12
WHERE id = $13;

-- name: SetSessionStarted :exec
UPDATE sessions SET started = $1 WHERE id = $2;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = $1;

-- name: InsertEvent :exec
INSERT INTO events (session_id, kind, at, payload) VALUES ($1, $2, $3, $4);

-- name: ListEvents :many
SELECT * FROM events ORDER BY seq;

-- name: NewestEventSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) AS seq FROM events;

-- name: OldestEventSeq :one
SELECT CAST(COALESCE(MIN(seq), 0) AS BIGINT) AS seq FROM events;

-- name: EventPageAfter :many
SELECT seq, session_id, kind, at, payload, write_id, answered FROM events WHERE seq > $1 ORDER BY seq LIMIT sqlc.arg('limit')::bigint;

-- name: PruneEvents :execrows
DELETE FROM events WHERE events.seq IN (
    SELECT pruned.seq FROM events AS pruned
    WHERE pruned.at < sqlc.arg(cutoff) AND pruned.seq < (SELECT MAX(newest.seq) FROM events AS newest)
    LIMIT sqlc.arg(batch)::bigint
);

-- name: ListStaleEngineSessionIDs :many
SELECT sessions.id FROM sessions
WHERE sessions.kind = 'engine'
  AND NOT EXISTS (SELECT 1 FROM events WHERE events.session_id = sessions.id AND events.at >= sqlc.arg(cutoff))
  AND sessions.id NOT IN (SELECT value FROM json_array_elements_text(sqlc.arg(live)::text::json) AS item(value))
ORDER BY sessions.id;

-- name: DeleteStaleEngineText :exec
DELETE FROM engine_text
WHERE session_id IN (SELECT value FROM json_array_elements_text(sqlc.arg(ids)::text::json) AS item(value))
  AND session_id IN (
    SELECT sessions.id FROM sessions
    WHERE sessions.kind = 'engine'
      AND NOT EXISTS (SELECT 1 FROM events WHERE events.session_id = sessions.id AND events.at >= sqlc.arg(cutoff))
      AND sessions.id NOT IN (SELECT value FROM json_array_elements_text(sqlc.arg(live)::text::json) AS item(value))
  );

-- name: DeleteStaleEngineSessions :exec
DELETE FROM sessions
WHERE sessions.id IN (SELECT value FROM json_array_elements_text(sqlc.arg(ids)::text::json) AS item(value))
  AND sessions.kind = 'engine'
  AND NOT EXISTS (SELECT 1 FROM events WHERE events.session_id = sessions.id AND events.at >= sqlc.arg(cutoff))
  AND sessions.id NOT IN (SELECT value FROM json_array_elements_text(sqlc.arg(live)::text::json) AS item(value));

-- name: InsertEngineSession :exec
INSERT INTO sessions (id, server, pane, kind, dir, state, changed, host, started, harness, model, effort)
VALUES ($1, '', '', $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: NameUnhostedSessions :execrows
UPDATE sessions SET host = sqlc.arg(host) WHERE host = '';

-- name: GetEngineSession :one
SELECT * FROM sessions WHERE id = $1 AND kind IN ('engine', 'step');

-- name: SetSessionTitle :exec
UPDATE sessions SET title = $1 WHERE id = $2 AND kind = 'engine' AND title = '';

-- name: RenameSession :execrows
UPDATE sessions SET title = $1 WHERE id = $2 AND kind = 'engine';

-- name: ListUntitledEngineSessions :many
SELECT sessions.id, sessions.dir, CAST(COALESCE((
    SELECT (orrery_internal.project_json(events.payload) #>> '{text}') FROM events
    WHERE events.session_id = sessions.id AND events.kind = 'engine_prompt'
    ORDER BY events.seq LIMIT 1
), '') AS TEXT) AS first_prompt
FROM sessions
WHERE sessions.kind = 'engine' AND sessions.title = ''
  AND EXISTS (SELECT 1 FROM events WHERE events.session_id = sessions.id AND events.kind = 'engine_prompt')
ORDER BY sessions.id;

-- name: GetUntitledEngineSession :one
SELECT sessions.id, sessions.dir, CAST(COALESCE((
    SELECT (orrery_internal.project_json(events.payload) #>> '{text}') FROM events
    WHERE events.session_id = sessions.id AND events.kind = 'engine_prompt'
    ORDER BY events.seq LIMIT 1
), '') AS TEXT) AS first_prompt
FROM sessions
WHERE sessions.kind = 'engine' AND sessions.title = ''
  AND EXISTS (SELECT 1 FROM events WHERE events.session_id = sessions.id AND events.kind = 'engine_prompt')
  AND sessions.id = $1;

-- name: SetSessionHeadline :exec
UPDATE sessions
SET headline = sqlc.arg(headline), headline_at = sqlc.arg(headline_at),
    conversation_summary = COALESCE(NULLIF(CAST(sqlc.arg(conversation_summary) AS TEXT), ''), conversation_summary)
WHERE id = sqlc.arg(id) AND kind = 'engine';

-- name: ListHeadlineDueSessions :many
SELECT sessions.id, sessions.dir, sessions.title, sessions.conversation_summary, sessions.headline_at, CAST(COALESCE((
    SELECT MAX(events.at) FROM events
    WHERE events.session_id = sessions.id AND events.kind = 'engine_turn_ended'
), 0) AS BIGINT) AS turn_at, CAST(COALESCE((
    SELECT (orrery_internal.project_json(events.payload) #>> '{text}') FROM events
    WHERE events.session_id = sessions.id AND events.kind = 'engine_prompt'
    ORDER BY events.seq LIMIT 1
), '') AS TEXT) AS first_prompt
FROM sessions
WHERE sessions.kind = 'engine'
  AND EXISTS (
      SELECT 1 FROM events
      WHERE events.session_id = sessions.id AND events.kind = 'engine_turn_ended' AND events.at > sessions.headline_at
  )
ORDER BY sessions.id;

-- name: GetHeadlineDueSession :one
SELECT sessions.id, sessions.dir, sessions.title, sessions.conversation_summary, sessions.headline_at, CAST(COALESCE((
    SELECT MAX(events.at) FROM events
    WHERE events.session_id = sessions.id AND events.kind = 'engine_turn_ended'
), 0) AS BIGINT) AS turn_at, CAST(COALESCE((
    SELECT (orrery_internal.project_json(events.payload) #>> '{text}') FROM events
    WHERE events.session_id = sessions.id AND events.kind = 'engine_prompt'
    ORDER BY events.seq LIMIT 1
), '') AS TEXT) AS first_prompt
FROM sessions
WHERE sessions.kind = 'engine'
  AND EXISTS (
      SELECT 1 FROM events
      WHERE events.session_id = sessions.id AND events.kind = 'engine_turn_ended' AND events.at > sessions.headline_at
  )
  AND sessions.id = $1;

-- name: ListRecentTurns :many
SELECT CAST(CASE WHEN events.kind = 'engine_prompt' THEN 'user' ELSE 'assistant' END AS TEXT) AS role,
       CAST((orrery_internal.project_json(events.payload) #>> '{text}') AS TEXT) AS text
FROM events
WHERE events.session_id = sqlc.arg(id)
  AND (events.kind = 'engine_prompt' OR (
      events.kind = 'engine_block'
      AND (orrery_internal.project_json(events.payload) #>> '{kind}') = 'text'
      AND (orrery_internal.project_json(events.payload) #>> '{role}') = 'assistant'
      AND COALESCE((orrery_internal.project_json(events.payload) #>> '{parentToolUseId}'), '') = ''
  ))
ORDER BY events.seq DESC
LIMIT sqlc.arg(items)::bigint;

-- name: ListEngineSessions :many
SELECT * FROM sessions WHERE kind IN ('engine', 'step') ORDER BY id;

-- name: ListKnownDirs :many
SELECT known.dir FROM (
    SELECT sessions.dir AS dir, CASE
        WHEN pg_input_is_valid(substring(sessions.changed FROM '^\s*([+-]?[0-9]+)'), 'bigint')
        THEN substring(sessions.changed FROM '^\s*([+-]?[0-9]+)')::bigint
        ELSE 0 END AS at FROM sessions
    WHERE sessions.kind = 'engine'
    UNION ALL
    SELECT steps.workspace AS dir, steps.started AS at FROM steps
) AS known
WHERE known.dir <> ''
GROUP BY known.dir
ORDER BY MAX(known.at) DESC, known.dir;

-- name: ListClaudeSessionDirectories :many
SELECT sessions.claude_session, CAST(COALESCE(CASE WHEN sessions.kind = 'step' THEN steps.workspace ELSE sessions.dir END, '') AS TEXT) AS dir
FROM sessions LEFT JOIN steps ON steps.id = sessions.id
WHERE sessions.claude_session <> ''
  AND COALESCE(CASE WHEN sessions.kind = 'step' THEN steps.workspace ELSE sessions.dir END, '') <> ''
ORDER BY sessions.id;

-- name: GetClaudeSessionDirectory :one
SELECT CAST(COALESCE(CASE WHEN sessions.kind = 'step' THEN steps.workspace ELSE sessions.dir END, '') AS TEXT) AS dir
FROM sessions LEFT JOIN steps ON steps.id = sessions.id
WHERE sessions.claude_session = $1
  AND COALESCE(CASE WHEN sessions.kind = 'step' THEN steps.workspace ELSE sessions.dir END, '') <> ''
ORDER BY sessions.id
LIMIT 1;

-- name: ListStepWorkspaces :many
SELECT worktree, workspace FROM steps WHERE worktree <> '' ORDER BY id;

-- name: ListHeadlessSessions :many
SELECT
    sessions.id, sessions.dir, sessions.state, sessions.changed, sessions.seen, sessions.question, sessions.reason,
    sessions.title, sessions.headline, sessions.conversation_summary, sessions.host, sessions.started,
    sessions.claude_session, sessions.harness, sessions.model, sessions.effort,
    sessions.latest_reply AS reply,
    sessions.newest_reply_at AS newest_reply,
    sessions.first_prompt_text AS first_prompt,
    sessions.latest_request_id AS request_id
FROM sessions
WHERE sessions.kind = 'engine'
  AND EXISTS (SELECT 1 FROM events WHERE events.session_id = sessions.id AND events.at >= sqlc.arg(cutoff))
ORDER BY sessions.id;

-- name: UpdateEngineSession :execrows
UPDATE sessions
SET state = $1, changed = $2, seen = $3, question = $4, claude_session = $5, reason = $6, held = $7, model = $8, native_thread = $9
WHERE id = $10 AND kind IN ('engine', 'step');

-- name: SetSessionLatestReply :exec
UPDATE sessions
SET latest_reply = sqlc.arg(latest_reply),
    newest_reply_at = GREATEST(newest_reply_at, CAST(sqlc.arg(at) AS BIGINT))
WHERE id = sqlc.arg(id);

-- name: SetSessionLatestRequest :exec
UPDATE sessions
SET latest_request_id = sqlc.arg(request_id),
    newest_reply_at = GREATEST(newest_reply_at, CAST(sqlc.arg(at) AS BIGINT))
WHERE id = sqlc.arg(id);

-- name: SetSessionFirstPrompt :exec
UPDATE sessions
SET first_prompt_text = sqlc.arg(text)
WHERE id = sqlc.arg(id) AND first_prompt_text = '';

-- name: UpdateEngineConsumed :execrows
UPDATE sessions
SET consumed = sqlc.arg(consumed),
    replay_from = COALESCE(sqlc.narg(replay_from), replay_from),
    turn_output = COALESCE(sqlc.narg(turn_output), turn_output),
    background = COALESCE(sqlc.narg(background), background),
    awaited = COALESCE(sqlc.narg(awaited), awaited)
WHERE id = sqlc.arg(id) AND kind IN ('engine', 'step');

-- name: UpdateEngineLaunch :execrows
UPDATE sessions
SET consumed = 0, replay_from = 0, background = FALSE, awaited = FALSE, prompts_from = sqlc.arg(prompts_from),
    carried = sqlc.arg(carried), model = sqlc.arg(model), effort = sqlc.arg(effort)
WHERE id = sqlc.arg(id) AND kind IN ('engine', 'step');

-- name: UpdateEngineUntrack :execrows
UPDATE sessions
SET consumed = NULL, replay_from = 0
WHERE id = sqlc.arg(id) AND kind IN ('engine', 'step');

-- name: UpsertEngineText :exec
INSERT INTO engine_text (session_id, message_id, block_index, parent_tool_use_id, kind, text)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (session_id, message_id, block_index, parent_tool_use_id)
DO UPDATE SET kind = excluded.kind, text = excluded.text;

-- name: DeleteEngineText :exec
DELETE FROM engine_text
WHERE session_id = $1 AND message_id = $2 AND block_index = $3 AND parent_tool_use_id = $4;

-- name: ClearEngineText :exec
DELETE FROM engine_text WHERE session_id = $1;

-- name: ListEngineText :many
SELECT * FROM engine_text WHERE session_id = $1
ORDER BY message_id, parent_tool_use_id, block_index;

-- name: ListUnfinishedEngineText :many
SELECT * FROM engine_text
ORDER BY session_id, message_id, parent_tool_use_id, block_index;

-- name: SessionEventsAfter :many
SELECT seq, session_id, kind, at, payload, write_id, answered FROM events
WHERE session_id = $1 AND seq > $2
ORDER BY seq LIMIT sqlc.arg('limit')::bigint;

-- name: SessionEventsBefore :many
SELECT seq, session_id, kind, at, payload, write_id, answered FROM events
WHERE session_id = $1 AND seq < $2
ORDER BY seq DESC LIMIT sqlc.arg('limit')::bigint;

-- name: SessionTurnEnds :many
SELECT seq, session_id, kind, at, payload, write_id, answered FROM events
WHERE session_id = $1 AND kind = 'engine_turn_ended'
ORDER BY seq;

-- name: LastTurnEnds :many
SELECT events.session_id, CAST(MAX(events.at) AS BIGINT) AS at FROM events
WHERE events.kind = 'session_changed' AND (orrery_internal.project_json(events.payload) #>> '{fields,state}') = 'done'
GROUP BY events.session_id
ORDER BY events.session_id;

-- name: CountEnginePrompts :one
SELECT COUNT(*) FROM events AS prompts
WHERE prompts.session_id = sqlc.arg(session_id) AND prompts.kind = 'engine_prompt'
  AND (orrery_internal.project_json(prompts.payload) #>> '{promptId}') = sqlc.arg(prompt_id)
  AND NOT (COALESCE((orrery_internal.project_json(prompts.payload) #>> '{sender}'), '') = 'event' AND EXISTS (
      SELECT 1 FROM prompt_states AS states
      WHERE states.session_id = prompts.session_id AND states.write_id = prompts.write_id
        AND states.state IN ('canceled', 'discarded')
        AND states.seq = (SELECT MAX(newest.seq) FROM prompt_states AS newest
                          WHERE newest.session_id = states.session_id AND newest.write_id = states.write_id)
  ));

-- name: InsertEnginePromptEvent :exec
INSERT INTO events (session_id, kind, at, payload, write_id) VALUES ($1, 'engine_prompt', $2, $3, $4);

-- name: InsertEngineTurnEndedEvent :exec
INSERT INTO events (session_id, kind, at, payload, answered) VALUES ($1, 'engine_turn_ended', $2, $3, $4);

-- name: ListHolderPrompts :many
SELECT events.write_id, CAST((orrery_internal.project_json(events.payload) #>> '{text}') AS TEXT) AS text FROM events
WHERE events.session_id = sqlc.arg(id) AND events.kind = 'engine_prompt' AND events.write_id <> ''
  AND (events.seq > (SELECT sessions.prompts_from FROM sessions WHERE sessions.id = sqlc.arg(id))
       OR events.write_id IN (SELECT value FROM json_array_elements_text((SELECT sessions.carried FROM sessions WHERE sessions.id = sqlc.arg(id))::json) AS item(value)))
ORDER BY events.seq;

-- Check for queued writes once before reading the event log. Keep the
-- uncorrelated EXISTS so even a generic plan skips both event scans when
-- all prompts have already started or settled.
-- name: ListOwedPrompts :many
WITH queued AS MATERIALIZED (
    SELECT latest.write_id FROM (
        SELECT DISTINCT ON (states.write_id) states.write_id, states.state
        FROM prompt_states AS states
        WHERE states.session_id = sqlc.arg(id)
        ORDER BY states.write_id, states.seq DESC
    ) AS latest
    WHERE latest.state = 'queued'
)
SELECT prompts.write_id, CAST(COALESCE((orrery_internal.project_json(prompts.payload) #>> '{promptId}'), '') AS TEXT) AS prompt_id,
       CAST((orrery_internal.project_json(prompts.payload) #>> '{text}') AS TEXT) AS text
FROM events AS prompts
WHERE prompts.session_id = sqlc.arg(id) AND prompts.kind = 'engine_prompt' AND prompts.write_id <> ''
  AND COALESCE((orrery_internal.project_json(prompts.payload) #>> '{sender}'), '') = 'owner'
  AND NOT EXISTS (SELECT 1 FROM sessions WHERE sessions.id = sqlc.arg(id) AND sessions.kind = 'step')
  AND EXISTS (SELECT 1 FROM queued)
  AND prompts.write_id IN (SELECT queued.write_id FROM queued)
  AND NOT EXISTS (
      SELECT 1 FROM events AS turns
      WHERE turns.session_id = sqlc.arg(id) AND turns.kind = 'engine_turn_ended' AND turns.seq > prompts.seq
        AND (turns.answered IS NULL OR EXISTS (
            SELECT 1 FROM json_array_elements_text(turns.answered::json) AS item(value) WHERE item.value = prompts.write_id))
  )
ORDER BY prompts.seq;

-- name: CountHolderPromptsUnanswered :one
SELECT COUNT(*) FROM events AS prompts
WHERE prompts.session_id = sqlc.arg(id) AND prompts.kind = 'engine_prompt' AND prompts.write_id <> ''
  AND (prompts.seq > (SELECT sessions.prompts_from FROM sessions WHERE sessions.id = sqlc.arg(id))
       OR prompts.write_id IN (SELECT value FROM json_array_elements_text((SELECT sessions.carried FROM sessions WHERE sessions.id = sqlc.arg(id))::json) AS item(value)))
  AND NOT EXISTS (
      SELECT 1 FROM events AS turns
      WHERE turns.session_id = sqlc.arg(id) AND turns.kind = 'engine_turn_ended' AND turns.seq > prompts.seq
        AND (turns.answered IS NULL OR EXISTS (
            SELECT 1 FROM json_array_elements_text(turns.answered::json) AS item(value) WHERE item.value = prompts.write_id))
  )
  AND NOT EXISTS (
      SELECT 1 FROM prompt_states AS states
      WHERE states.session_id = sqlc.arg(id) AND states.write_id = prompts.write_id
        AND states.state IN ('canceled', 'discarded')
        AND states.seq = (SELECT MAX(newest.seq) FROM prompt_states AS newest
                          WHERE newest.session_id = states.session_id AND newest.write_id = states.write_id)
  );

-- name: ListTurnCallBlocks :many
SELECT CAST((orrery_internal.project_json(events.payload) #>> '{toolUseId}') AS TEXT) AS tool_use_id, events.at FROM events
WHERE events.session_id = sqlc.arg(id) AND events.kind = 'engine_block' AND (orrery_internal.project_json(events.payload) #>> '{kind}') = 'tool_call'
  AND COALESCE((orrery_internal.project_json(events.payload) #>> '{parentToolUseId}'), '') = ''
  AND events.seq > (
      SELECT CAST(COALESCE(MAX(turns.seq), 0) AS BIGINT) FROM events AS turns
      WHERE turns.session_id = sqlc.arg(id) AND turns.kind = 'engine_turn_ended'
  )
ORDER BY events.seq;

-- name: ListTurnRequests :many
SELECT CAST((orrery_internal.project_json(events.payload) #>> '{requestId}') AS TEXT) AS request_id,
       CAST((orrery_internal.project_json(events.payload) #>> '{toolUseId}') AS TEXT) AS tool_use_id, events.at
FROM events
WHERE events.session_id = sqlc.arg(id) AND events.kind = 'engine_request'
  AND COALESCE(((orrery_internal.project_json(events.payload) #>> '{refused}')::boolean::integer), 0) = 0
  AND events.seq > (
      SELECT CAST(COALESCE(MAX(turns.seq), 0) AS BIGINT) FROM events AS turns
      WHERE turns.session_id = sqlc.arg(id) AND turns.kind = 'engine_turn_ended'
  )
ORDER BY events.seq;

-- name: ListTurnCallLongs :many
SELECT CAST((orrery_internal.project_json(events.payload) #>> '{toolUseId}') AS TEXT) AS tool_use_id FROM events
WHERE events.session_id = sqlc.arg(id) AND events.kind = 'engine_call_long'
  AND events.seq > (
      SELECT CAST(COALESCE(MAX(turns.seq), 0) AS BIGINT) FROM events AS turns
      WHERE turns.session_id = sqlc.arg(id) AND turns.kind = 'engine_turn_ended'
  )
ORDER BY events.seq;

-- name: ListQuietSessions :many
SELECT sessions.id FROM sessions
WHERE sessions.kind = 'engine' AND EXISTS (
    SELECT 1 FROM events AS interrupts
    WHERE interrupts.session_id = sessions.id AND interrupts.kind = 'engine_interrupt'
      AND interrupts.seq > COALESCE((
          SELECT MAX(owners.seq) FROM events AS owners
          WHERE owners.session_id = sessions.id AND owners.kind = 'engine_prompt'
            AND COALESCE((orrery_internal.project_json(owners.payload) #>> '{sender}'), '') IN ('owner', 'engine')
      ), 0)
)
ORDER BY sessions.id;

-- name: InsertStep :exec
INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree, checkout_head, checkout_hash,
                   done_value, read_only, owned, unowned, gate, gate_name, gate_source, gate_needs, gate_limit,
                   model_limit, started, checks, result, status, end_value, reason, ended, doing, verdicts, epic, task,
                   loop_stage, loop_stage_from, agents, caller, host, purpose, unjudged, triage_gate, role,
                   prompt_bytes, prompt_sections, scratch)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, '[]', '', '', '', '', 0, '', '[]', $21, $22, $23, $24, $25, $26, $27, $28,
        $29, $30, $31, $32, $33, $34);

-- name: GetStep :one
SELECT * FROM step_details WHERE id = $1;

-- name: ListOpenSteps :many
SELECT * FROM step_details WHERE end_value = '' ORDER BY id;

-- name: ListLabelledSteps :many
SELECT * FROM step_details
WHERE epic <> '' AND (CAST(sqlc.arg(task) AS TEXT) = '' OR task = CAST(sqlc.arg(task) AS TEXT))
ORDER BY started, id;

-- name: ListEpicSteps :many
SELECT * FROM step_details WHERE epic = sqlc.arg(epic) ORDER BY started, id;

-- name: ListEpicTaskSteps :many
SELECT * FROM step_details WHERE epic = sqlc.arg(epic) AND task = ANY(sqlc.arg(tasks)::text[]) ORDER BY started, id;

-- name: ListLabelledStepListings :many
SELECT * FROM step_session_listings
WHERE epic <> '' AND (CAST(sqlc.arg(task) AS TEXT) = '' OR task = CAST(sqlc.arg(task) AS TEXT))
ORDER BY started, id;

-- name: ListEpicStepListings :many
SELECT * FROM step_session_listings WHERE epic = sqlc.arg(epic) ORDER BY started, id;

-- name: ListEpicTaskStepListings :many
SELECT * FROM step_session_listings WHERE epic = sqlc.arg(epic) AND task = sqlc.arg(task) ORDER BY started, id;

-- name: ListOpenStepListings :many
SELECT * FROM step_session_listings WHERE end_value = '' AND epic <> '' ORDER BY started, id;

-- name: CountLabelledSteps :many
SELECT epic, task, COUNT(*) AS steps FROM steps WHERE epic <> '' GROUP BY epic, task;

-- name: ListLimitedSteps :many
SELECT * FROM step_details WHERE end_value = '' AND loop_limited = TRUE ORDER BY started, id;

-- name: ListPendingCallerSteps :many
SELECT * FROM step_details AS steps
WHERE steps.end_value <> '' AND steps.caller <> '' AND steps.caller = $1
  AND NOT EXISTS (
      SELECT 1 FROM caller_events
      WHERE caller_events.event = 'step:' || steps.id AND caller_events.session = steps.caller
  )
ORDER BY steps.ended, steps.id;

-- name: InsertStepCallerWakeOnce :exec
INSERT INTO step_caller_wakes (step, wake_id, cause, created) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING;

-- name: ListCallerWakes :many
SELECT step_caller_wakes.wake_id, step_caller_wakes.cause, sqlc.embed(step_details),
       sessions.id AS caller_id, sessions.kind AS caller_kind, sessions.server AS caller_server,
       sessions.pane AS caller_pane, sessions.state AS caller_state
FROM step_caller_wakes
JOIN step_details ON step_details.id = step_caller_wakes.step
JOIN sessions ON sessions.id = step_details.caller
WHERE step_details.caller <> ''
  AND NOT EXISTS (
      SELECT 1 FROM caller_events
      WHERE caller_events.event = step_caller_wakes.wake_id AND caller_events.session = step_details.caller
  )
ORDER BY step_caller_wakes.created, step_caller_wakes.wake_id;

-- name: ListStepFacts :many
SELECT id, loop_round, started, ended, lines_counted, lines_files, lines_added, lines_removed
FROM steps WHERE id = ANY(sqlc.arg(ids)::text[]) ORDER BY id;

-- name: ListCallerStepListings :many
SELECT * FROM step_session_listings AS step_listings
WHERE step_listings.caller = sqlc.arg(caller)
  AND (CAST(sqlc.arg(epic) AS TEXT) = '' OR step_listings.epic = CAST(sqlc.arg(epic) AS TEXT))
  AND (step_listings.end_value = '' OR step_listings.id IN (
      SELECT recent.id FROM step_listings AS recent
      WHERE recent.caller = sqlc.arg(caller) AND recent.end_value <> ''
        AND (CAST(sqlc.arg(epic) AS TEXT) = '' OR recent.epic = CAST(sqlc.arg(epic) AS TEXT))
      ORDER BY recent.ended DESC, recent.id DESC
      LIMIT 20))
ORDER BY started, id;

-- name: UpdateStepReturn :exec
UPDATE steps
SET result = $1, checks = $2,
    loop_seq = (SELECT CAST(COALESCE(MAX(events.seq), 0) AS BIGINT) FROM events WHERE events.session_id = steps.id),
    gate_grant = '', gate_holder = '', gate_round = 0
WHERE id = $3;

-- name: UpdateStepLoop :exec
UPDATE steps
SET loop_round = $1, loop_failures = $2, loop_nudge = $3, loop_owner_nudge = $4, loop_nudged = $5, loop_held = $6,
    loop_judged = $7, loop_limited = $8, loop_limit_kind = $9, loop_limit_resets = $10, loop_gate_from = $11,
    loop_stage = $12, loop_stage_from = $13, loop_escalated = $14
WHERE id = $15;

-- name: UpdateStepGate :exec
UPDATE steps SET gate_grant = $1, gate_holder = $2, gate_round = $3 WHERE id = $4;

-- name: GetStepTurnEnd :one
SELECT events.seq, CAST(((orrery_internal.project_json(events.payload) #>> '{isError}')::boolean::integer) AS BIGINT) AS is_error, sessions.turn_output,
       sessions.awaited, steps.loop_seq,
       CAST(COALESCE((orrery_internal.project_json(events.payload) #>> '{terminalReason}'), '') AS TEXT) AS terminal_reason,
       CAST(COALESCE((orrery_internal.project_json(events.payload) #>> '{result}'), '') AS TEXT) AS turn_result
FROM events
JOIN sessions ON sessions.id = events.session_id
JOIN steps ON steps.id = events.session_id
WHERE events.session_id = sqlc.arg(id) AND events.kind = 'engine_turn_ended'
  AND events.seq > (
      SELECT CAST(COALESCE(MAX(prompts.seq), 0) AS BIGINT) FROM events AS prompts
      WHERE prompts.session_id = sqlc.arg(id) AND prompts.kind = 'engine_prompt'
  )
ORDER BY events.seq DESC
LIMIT 1;

-- name: ListStepBlocks :many
SELECT at, payload FROM events
WHERE session_id = sqlc.arg(id) AND kind = 'engine_block'
ORDER BY seq DESC
LIMIT sqlc.arg(count)::bigint;

-- name: UpdateStepWatch :exec
UPDATE steps SET verdicts = $1, doing = $2 WHERE id = $3;

-- name: UpdateStepEnd :exec
UPDATE steps SET end_value = $1, status = $2, reason = $3, fault = $4, ended = $5 WHERE id = $6;

-- name: SetStepPurpose :exec
UPDATE steps SET purpose = $1 WHERE id = $2 AND purpose = '';

-- name: UpdateStepLines :exec
UPDATE steps SET lines_counted = $1, lines_files = $2, lines_added = $3, lines_removed = $4 WHERE id = $5;

-- name: InsertGrant :exec
INSERT INTO grants (id, project, client_pid, client_start, pools, command, granted, holder, host, client_host, kind, expectation)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12);

-- name: InsertGrantMember :exec
INSERT INTO grant_members (host, member, grant_id, pool, position) VALUES ($1, $2, $3, $4, $5);

-- name: CountMemberGrants :one
SELECT COUNT(*) FROM grant_members WHERE host = $1 AND member = $2;

-- name: DeleteGrantMembers :exec
DELETE FROM grant_members WHERE grant_id = $1;

-- name: DeleteGrant :exec
DELETE FROM grants WHERE id = $1;

-- name: ListGrants :many
SELECT * FROM grants ORDER BY granted, id;

-- name: ListGrantMembers :many
SELECT * FROM grant_members ORDER BY grant_id, position;

-- name: InsertHold :exec
INSERT INTO holds (host, member, since) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: DeleteHold :exec
DELETE FROM holds WHERE host = $1 AND member = $2;

-- name: ListHolds :many
SELECT * FROM holds ORDER BY member, host;

-- name: ListUnhostedHolds :many
SELECT member, since FROM holds WHERE host = '' ORDER BY member;

-- name: DeleteUnhostedHolds :exec
DELETE FROM holds WHERE host = '';

-- name: UpsertPendingNotice :exec
INSERT INTO pending_notices (id, pane, session, state, time, phase, due, delay_served, watch_logged, source_kind, source, silent, epic, host, design, design_epic, design_contract, design_question, design_step, alert_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)
ON CONFLICT (id) DO UPDATE SET pane = excluded.pane, session = excluded.session, state = excluded.state,
    time = excluded.time, phase = excluded.phase, due = excluded.due, delay_served = excluded.delay_served,
    watch_logged = excluded.watch_logged, source_kind = excluded.source_kind, source = excluded.source,
    silent = excluded.silent, epic = excluded.epic, host = excluded.host,
    design = excluded.design, design_epic = excluded.design_epic, design_contract = excluded.design_contract,
    design_question = excluded.design_question, design_step = excluded.design_step, alert_id = excluded.alert_id;

-- name: NameUnhostedPaneNotices :execrows
UPDATE pending_notices SET host = sqlc.arg(host) WHERE pane <> '' AND host = '';

-- name: RaiseNoticeIDFloor :exec
UPDATE pending_notice_ids SET high = GREATEST(high, sqlc.arg(id)) WHERE id = 1;

-- name: DeletePendingNotice :exec
DELETE FROM pending_notices WHERE id = $1;

-- name: ListPendingNotices :many
SELECT * FROM pending_notices ORDER BY id;

-- name: GetNoticeIDFloor :one
SELECT high FROM pending_notice_ids WHERE id = 1;

-- name: DeleteUnhostedPaneDuplicatePushes :exec
DELETE FROM pushed_notices WHERE host = '' AND pane <> ''
    AND EXISTS (SELECT 1 FROM pushed_notices AS named WHERE named.host = sqlc.arg(host)
        AND named.pane = pushed_notices.pane AND named.session = pushed_notices.session);

-- name: NameUnhostedPanePushes :execrows
UPDATE pushed_notices SET host = sqlc.arg(host) WHERE pane <> '' AND host = '';

-- name: UpdateUnreadNoticeHistory :execrows
UPDATE notice_history SET state = $1, title = $2, body = $3, block = $4, block_ref = $5, time = $6, message = $7
WHERE id = (
    SELECT newest.id FROM notice_history AS newest
    WHERE newest.host = $8 AND newest.pane = $9 AND newest.session = $10 AND newest.epic = $11
        AND newest.alert = $12 AND newest.account = $13 AND newest.design = $14 AND newest.design_epic = $15
        AND newest.design_contract = $16 AND newest.design_question = $17 AND newest.design_step = $18
    ORDER BY newest.id DESC LIMIT 1
) AND read = FALSE;

-- name: InsertNoticeHistory :exec
INSERT INTO notice_history (host, pane, session, epic, alert, account, design, design_epic, design_contract, design_question, design_step, state, title, body, block, block_ref, time, message)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18);

-- name: MarkNoticeHistoryRead :exec
UPDATE notice_history SET read = TRUE
WHERE host = $1 AND pane = $2 AND session = $3 AND epic = $4 AND alert = $5 AND account = $6
    AND design = $7 AND design_epic = $8 AND design_contract = $9 AND design_question = $10 AND design_step = $11
    AND time <= $12;

-- name: CountUnreadNoticeHistory :one
SELECT COUNT(*) FROM notice_history
WHERE host = $1 AND pane = $2 AND session = $3 AND epic = $4 AND alert = $5 AND account = $6
    AND design = $7 AND design_epic = $8 AND design_contract = $9 AND design_question = $10 AND design_step = $11
    AND read = FALSE;

-- name: NameUnhostedPaneHistory :execrows
UPDATE notice_history SET host = sqlc.arg(host) WHERE pane <> '' AND host = '';

-- name: MarkAllNoticeHistoryRead :exec
UPDATE notice_history SET read = TRUE;

-- name: ListNoticeHistorySince :many
SELECT * FROM notice_history WHERE time >= $1 ORDER BY time DESC, id DESC;

-- name: ListUnreadNoticeHistoryKeys :many
SELECT DISTINCT host, pane, session, epic, alert, account, design, design_epic, design_contract, design_question,
    design_step
FROM notice_history
WHERE read = FALSE
ORDER BY host, pane, session, epic, alert, account, design, design_epic, design_contract, design_question, design_step;

-- name: UpsertAccountLimitAnswer :exec
INSERT INTO account_limit_answers (account, reset, claim, choice, answered) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (account, reset) DO UPDATE SET claim = excluded.claim, choice = excluded.choice,
    answered = excluded.answered;

-- name: GetAccountLimitAnswer :one
SELECT * FROM account_limit_answers WHERE account = $1 AND reset = $2;

-- name: ListAccountLimitAnswers :many
SELECT * FROM account_limit_answers ORDER BY account, reset;

-- name: DeleteAccountLimitAnswer :exec
DELETE FROM account_limit_answers WHERE account = $1 AND reset = $2;

-- name: InsertEpic :exec
INSERT INTO epics (id, repository, base, stored_base, title, approved, intent, care, approach, release_then, checks,
    phase, created, changed, workflow, workflow_text, workflow_sha256, phase_at, steerer, host)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20);

-- name: CountEpic :one
SELECT COUNT(*) FROM epics WHERE id = $1;

-- name: GetEpic :one
SELECT * FROM epics WHERE id = $1;

-- name: GetEpicHost :one
SELECT host FROM epics WHERE id = $1;

-- name: AdoptEpicHosts :exec
UPDATE epics SET host = $1 WHERE host = '';

-- name: AdoptStepHosts :exec
UPDATE steps SET host = $1 WHERE host = '';

-- name: ListEpics :many
SELECT sqlc.embed(epics), CAST(COALESCE(epic_revisions.revision, 0) AS BIGINT) AS revision
FROM epics LEFT JOIN epic_revisions ON epic_revisions.epic = epics.id
ORDER BY epics.id;

-- name: ListEpicListings :many
SELECT epics.id, epics.repository, epics.host, epics.title, epics.phase, epics.phase_at, epics.created, epics.changed,
    epics.steerer, epics.paused, epics.pause_source, epics.parked, epics.park_class, epics.release_tag,
    CAST(COALESCE(epic_revisions.revision, 0) AS BIGINT) AS revision, epic_seen.at AS seen_at,
    CAST((SELECT COUNT(*) FROM epic_questions WHERE epic_questions.epic = epics.id AND epic_questions.state = 'open')
        AS BIGINT) AS open_questions,
    CAST((EXISTS (SELECT 1 FROM sessions WHERE sessions.id = epics.steerer AND sessions.state <> 'stopped'))::integer AS BIGINT) AS steerer_heard
FROM epics
LEFT JOIN epic_revisions ON epic_revisions.epic = epics.id
LEFT JOIN epic_seen ON epic_seen.epic = epics.id
ORDER BY epics.id;

-- name: ListBuildEpics :many
SELECT epics.id FROM epics
WHERE epics.base <> '' AND epics.phase NOT IN ('clean', 'ended_with_gaps', 'released', 'done', 'stopped',
    'closed_superseded', 'closed_shipped', 'closed_abandoned')
  AND EXISTS (SELECT 1 FROM epic_tasks WHERE epic_tasks.epic = epics.id AND epic_tasks.status = 'open')
ORDER BY epics.id;

-- name: MoveEpicRevision :exec
INSERT INTO epic_revisions (epic, revision) VALUES ($1, 1)
ON CONFLICT (epic) DO UPDATE SET revision = epic_revisions.revision + 1;

-- name: ListEvidenceRunEpics :many
SELECT DISTINCT epic FROM evidence_runs WHERE id = ANY(sqlc.arg(runs)::text[]);

-- name: GetEpicRevision :one
SELECT revision FROM epic_revisions WHERE epic = $1;

-- name: UpdateEpicChanged :exec
UPDATE epics SET changed = $1 WHERE id = $2;

-- name: SetEpicBranch :exec
UPDATE epics SET branch = $1 WHERE id = $2;

-- name: ListUnsummarizedEpics :many
SELECT * FROM epics WHERE summary = '' ORDER BY id;

-- name: SetEpicSummary :exec
UPDATE epics SET summary = $1 WHERE id = $2 AND summary = '';

-- name: ListUnreportedEpics :many
SELECT * FROM epics
WHERE (phase IN ('released', 'done', 'ended_with_gaps')
       OR (phase IN ('closed_superseded', 'closed_shipped', 'closed_abandoned') AND closed_by = 'planner'))
  AND report_phase <> phase
ORDER BY id;

-- name: GetUnreportedEpic :one
SELECT * FROM epics
WHERE (phase IN ('released', 'done', 'ended_with_gaps')
       OR (phase IN ('closed_superseded', 'closed_shipped', 'closed_abandoned') AND closed_by = 'planner'))
  AND report_phase <> phase
  AND id = $1;

-- name: SetEpicReport :exec
UPDATE epics
SET report_phase = sqlc.arg(report_phase), report_shipped = sqlc.arg(shipped),
    report_not_shipped = sqlc.arg(not_shipped), report_why = sqlc.arg(why)
WHERE id = sqlc.arg(id) AND phase = sqlc.arg(report_phase) AND report_phase <> sqlc.arg(report_phase);

-- name: MoveEpicStoredBase :exec
UPDATE epics SET stored_base = $1, candidate = '' WHERE id = $2;

-- name: MoveEpicBase :execrows
UPDATE epics SET base = sqlc.arg(to_base), stored_base = sqlc.arg(to_base)
WHERE epics.id = sqlc.arg(id) AND epics.base = sqlc.arg(from_base) AND epics.stored_base = sqlc.arg(from_base)
    AND epics.branch = '' AND epics.candidate = ''
    AND NOT EXISTS (SELECT 1 FROM epic_tasks WHERE epic_tasks.epic = epics.id);

-- name: TakeEpicMain :execrows
UPDATE epics SET base = sqlc.arg(base), stored_base = sqlc.arg(stored_base), candidate = sqlc.arg(candidate)
WHERE id = sqlc.arg(id) AND stored_base = sqlc.arg(from_stored_base);

-- name: InsertEpicMainTake :exec
INSERT INTO epic_main_takes (epic, seq, path, created) VALUES ($1, $2, $3, $4);

-- name: MaxEpicMainTakeSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) FROM epic_main_takes WHERE epic = $1;

-- name: ListEpicMainTakes :many
SELECT * FROM epic_main_takes WHERE epic = $1 ORDER BY seq;

-- name: ListEpicsTakingMain :many
SELECT DISTINCT epic_main_takes.epic FROM epic_main_takes
LEFT JOIN epic_node_runs
    ON epic_node_runs.epic = epic_main_takes.epic AND epic_node_runs.path = epic_main_takes.path
WHERE epic_node_runs.state IS NULL OR epic_node_runs.state != 'ended'
ORDER BY epic_main_takes.epic;

-- name: SetEpicCandidate :exec
UPDATE epics SET candidate = $1 WHERE id = $2;

-- name: SetEpicPhase :exec
UPDATE epics
SET phase = sqlc.arg(phase), phase_at = CASE WHEN phase = sqlc.arg(phase) THEN phase_at ELSE sqlc.arg(at) END
WHERE id = sqlc.arg(id);

-- name: SetEpicClosed :exec
UPDATE epics SET closed_by = sqlc.arg(closed_by), superseded_by = sqlc.arg(superseded_by), parked = '', park_class = ''
WHERE id = sqlc.arg(id);

-- name: EndRunningEpicNodeRuns :exec
UPDATE epic_node_runs SET state = 'ended', outcome = '', ended = sqlc.arg(ended)
WHERE epic = sqlc.arg(epic) AND state = 'running';

-- name: ConsumePendingEpicTriggers :exec
UPDATE epic_triggers SET state = 'consumed' WHERE epic = $1 AND state = 'pending';

-- name: InsertEpicFailure :exec
INSERT INTO epic_failures (epic, position, id, text, rating, response, verb) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: ListEpicFailures :many
SELECT * FROM epic_failures WHERE epic = $1 ORDER BY position;

-- name: InsertEpicAddition :exec
INSERT INTO epic_additions (epic, position, location, what, why, cost) VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListEpicAdditions :many
SELECT * FROM epic_additions WHERE epic = $1 ORDER BY position;

-- name: InsertEpicRequirement :exec
INSERT INTO epic_requirements (epic, position, id, text, evidence, kind, item) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: ListEpicRequirements :many
SELECT * FROM epic_requirements WHERE epic = $1 ORDER BY position;

-- name: SetEpicRequirementItem :execrows
UPDATE epic_requirements SET item = sqlc.arg(item) WHERE epic = sqlc.arg(epic) AND id = sqlc.arg(id);

-- name: InsertEpicPremise :exec
INSERT INTO epic_premises (epic, position, id, text, if_wrong, survives) VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListEpicPremises :many
SELECT * FROM epic_premises WHERE epic = $1 ORDER BY position;

-- name: InsertEpicExclusion :exec
INSERT INTO epic_exclusions (epic, position, text) VALUES ($1, $2, $3);

-- name: ListEpicExclusions :many
SELECT * FROM epic_exclusions WHERE epic = $1 ORDER BY position;

-- name: InsertEpicAlternative :exec
INSERT INTO epic_alternatives (epic, position, alternative, why_not, reconsider) VALUES ($1, $2, $3, $4, $5);

-- name: ListEpicAlternatives :many
SELECT * FROM epic_alternatives WHERE epic = $1 ORDER BY position;

-- name: InsertEpicReleaseStep :exec
INSERT INTO epic_release_steps (epic, position, step, target, undo, kind, params, source) VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: ListEpicReleaseSteps :many
SELECT * FROM epic_release_steps WHERE epic = $1 ORDER BY position;

-- name: DeleteEpicReleaseSteps :exec
DELETE FROM epic_release_steps WHERE epic = $1;

-- name: InsertEpicReleaseRun :exec
INSERT INTO epic_release_runs (epic, part, position, attempt, step, start, head, finish, commits, evidence, passed,
    reason, at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (epic, part, position, attempt) DO NOTHING;

-- name: ListEpicReleaseRuns :many
SELECT * FROM epic_release_runs WHERE epic = $1 ORDER BY attempt, part, position;

-- name: StartEpicRelease :exec
UPDATE epics SET phase = 'releasing', phase_at = $1 WHERE id = $2 AND phase = 'clean';

-- name: ResumeEpicRelease :exec
UPDATE epics SET phase = 'releasing', phase_at = $1 WHERE id = $2 AND phase = 'stopped';

-- name: StopEpicRelease :exec
UPDATE epics SET phase = 'stopped', phase_at = $1 WHERE id = $2 AND phase = 'releasing';

-- name: ReplanEpicRelease :execrows
UPDATE epics SET phase = 'correcting', phase_at = $1 WHERE id = $2 AND phase IN ('releasing', 'stopped');

-- name: CleanReplannedEpic :exec
UPDATE epics SET phase = 'clean', phase_at = $1 WHERE id = $2 AND phase = 'correcting';

-- name: InsertEpicGate :exec
INSERT INTO epic_gates (epic, position, name, argv, limit_seconds, needs, agent, must, must_not, always, note,
    cores, memory, gpu, vram)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15);

-- name: ListEpicGates :many
SELECT * FROM epic_gates WHERE epic = $1 ORDER BY position;

-- name: InsertEpicGateList :exec
INSERT INTO epic_gate_lists (epic, list, position, gate) VALUES ($1, $2, $3, $4);

-- name: ListEpicDoneGates :many
SELECT * FROM epic_gate_lists WHERE epic = $1 AND list = 'done' ORDER BY position;

-- name: ListEpicReviewGates :many
SELECT * FROM epic_gate_lists WHERE epic = $1 AND list = 'review' ORDER BY position;

-- name: InsertEpicWorkflowNode :exec
INSERT INTO epic_workflow_nodes (epic, position, id, parent, kind) VALUES ($1, $2, $3, $4, $5);

-- name: ListEpicWorkflowNodes :many
SELECT * FROM epic_workflow_nodes WHERE epic = $1 ORDER BY position;

-- name: ListAllEpicWorkflowNodes :many
SELECT * FROM epic_workflow_nodes ORDER BY epic, position;

-- name: AssignmentStartBlocked :one
-- A kick, pause or planner claim may have landed since the interpreter read T1.
SELECT EXISTS (
    SELECT FROM epic_tasks t JOIN epics e ON e.id = t.epic
    WHERE t.epic = $1 AND t.seq = 1 AND t.turn = 0 AND t.generation = 0
      AND (e.paused <> 0 OR e.phase = 'held' OR t.status <> 'open'
        OR EXISTS (SELECT FROM epic_triggers WHERE epic = $1 AND state = 'pending')
        OR EXISTS (SELECT FROM epic_turns WHERE epic = $1 AND state = 'running')
        OR EXISTS (SELECT FROM planner_actions WHERE epic = $1 AND state = 'pending')
        OR EXISTS (SELECT FROM epic_questions WHERE epic = $1 AND state = 'open'))
);

-- name: InsertEpicNodeRun :exec
INSERT INTO epic_node_runs (epic, path, id, node, kind, task, round, state, outcome, loop_round, granted, mark, started, ended, attempt)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
ON CONFLICT (epic, path) DO NOTHING;

-- name: ListEpicNodeRuns :many
SELECT * FROM epic_node_runs WHERE epic = $1 ORDER BY path;

-- name: ListOpenEpicNodeRunStates :many
SELECT epic_node_runs.epic, epic_node_runs.path, epic_node_runs.kind, epic_node_runs.state, epic_node_runs.outcome,
       epic_node_runs.attempt
FROM epics
-- Keep the lookup per open epic even when most of the history is closed.
CROSS JOIN LATERAL (
    SELECT n.epic, n.path, n.kind, n.state, n.outcome, n.attempt
    FROM epic_node_runs AS n WHERE n.epic = epics.id OFFSET 0
) AS epic_node_runs
WHERE epics.phase NOT IN ('closed_superseded', 'closed_shipped', 'closed_abandoned')
ORDER BY epics.id, epic_node_runs.path;

-- name: EndEpicNodeRun :exec
UPDATE epic_node_runs SET state = 'ended', outcome = $1, ended = $2, output = $3 WHERE epic = $4 AND path = $5 AND state = 'running';

-- name: PrepareEpicNodeRun :exec
UPDATE epic_node_runs SET revision = $1, refs = $2
WHERE epic = $3 AND path = $4 AND attempt = $5 AND state = 'running' AND revision = '';

-- name: ClearEpicNodeRevision :execrows
UPDATE epic_node_runs SET revision = '', result = ''
WHERE epic = $1 AND path = $2 AND attempt = $3 AND state = 'running';

-- name: RecordEpicNodeResult :exec
UPDATE epic_node_runs SET result = $1
WHERE epic = $2 AND path = $3 AND attempt = $4 AND state = 'running' AND result = '';

-- name: PrepareEpicSyncRun :execrows
UPDATE epic_node_runs SET revision = $1, result = $2
WHERE epic = $3 AND path = $4 AND attempt = $5 AND state = 'running' AND result = '';

-- name: CheckEpicNodeRefs :execrows
UPDATE epic_node_runs SET refs_checked = 1
WHERE epic = $1 AND path = $2 AND attempt = $3 AND state = 'running' AND refs_checked = 0;

-- name: ParkEpicNodeRun :execrows
UPDATE epic_node_runs SET state = 'parked', outcome = $1, output = $2
WHERE epic = $3 AND path = $4 AND attempt = $5 AND state = 'running';

-- name: ClaimEpicNodeRunWork :execrows
UPDATE epic_node_runs SET revision = $1, refs = $2, result = $3
WHERE epic = $4 AND path = $5 AND attempt = $6 AND state = 'running' AND revision = '';

-- name: EndEpicNodeRunAttempt :execrows
UPDATE epic_node_runs SET state = 'ended', outcome = $1, ended = $2, output = $3
WHERE epic = $4 AND path = $5 AND attempt = $6 AND state = 'running';

-- name: GetEpicNodeRun :one
SELECT * FROM epic_node_runs WHERE epic = $1 AND path = $2;

-- name: CountRunningEpicNodeRun :one
SELECT CAST(COUNT(*) AS BIGINT) FROM epic_node_runs WHERE epic = $1 AND path = $2 AND state = 'running';

-- name: RetryEpicNode :execrows
UPDATE epic_node_runs SET state = 'running', attempt = attempt + 1, outcome = '', output = '', revision = '',
    refs = '', refs_checked = 0, result = '', ended = 0
WHERE epic = $1 AND node = $2 AND kind <> 'loop' AND state = 'parked';

-- name: RetryEpicNodeRun :execrows
UPDATE epic_node_runs SET state = 'running', attempt = attempt + 1, outcome = '', output = '', revision = '',
    refs = '', refs_checked = 0, result = '', ended = 0
WHERE epic = $1 AND path = $2 AND kind <> 'loop' AND state = 'parked';

-- name: RebuildEpicTaskRun :execrows
UPDATE epic_node_runs SET state = 'running', attempt = attempt + 1, outcome = '', output = '', revision = '',
    refs = '', refs_checked = 0, result = '', ended = 0
WHERE epic = $1 AND path = $2 AND attempt = $3 AND kind = 'build' AND state = 'ended';

-- name: NextEpicNodeRunAttempt :execrows
UPDATE epic_node_runs SET attempt = attempt + 1, outcome = '', output = '', revision = '', refs = '', refs_checked = 0,
    result = '', ended = 0
WHERE epic = $1 AND path = $2 AND attempt = $3 AND state = 'running';

-- name: UnparkEpicNodeRun :execrows
UPDATE epic_node_runs SET state = 'running', outcome = '', output = ''
WHERE epic = $1 AND path = $2 AND attempt = $3 AND state = 'parked';

-- name: RetryFailedEpicIntegrateRun :execrows
UPDATE epic_node_runs SET state = 'running', attempt = attempt + 1, outcome = '', output = '', refs_checked = 0, ended = 0
WHERE epic = $1 AND path = $2 AND kind = 'integrate' AND state = 'ended' AND outcome = 'failed';

-- name: MoveEpicLoopRound :exec
UPDATE epic_node_runs SET loop_round = loop_round + 1
WHERE epic = $1 AND path = $2 AND kind = 'loop' AND state = 'running' AND loop_round = $3;

-- name: ParkEpicLoopRun :execrows
UPDATE epic_node_runs SET state = 'parked'
WHERE epic = $1 AND path = $2 AND kind = 'loop' AND state = 'running' AND loop_round = $3;

-- name: InsertEpicTrigger :exec
INSERT INTO epic_triggers (epic, id, cause, state, turn, created) VALUES ($1, $2, $3, $4, $5, $6);

-- name: InsertEpicTriggerOnce :exec
INSERT INTO epic_triggers (epic, id, cause, state, turn, created) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (epic, id) DO NOTHING;

-- name: CountEpicTrigger :one
SELECT CAST(COUNT(*) AS BIGINT) FROM epic_triggers WHERE epic = $1 AND id = $2;

-- name: InsertEpicDecision :exec
INSERT INTO epic_decisions (epic, seq, client_id, text, time, question, maker, maker_session, recipient)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: GetEpicDecisionByClientID :one
SELECT * FROM epic_decisions WHERE epic = $1 AND client_id = $2;

-- name: MaxEpicDecisionSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) FROM epic_decisions WHERE epic = $1;

-- name: ListEpicDecisions :many
SELECT * FROM epic_decisions WHERE epic = $1 ORDER BY seq;

-- name: ListAddressedEpicDecisions :many
SELECT epic_decisions.*, epics.title FROM epic_decisions
JOIN epics ON epics.id = epic_decisions.epic
WHERE epic_decisions.recipient != ''
ORDER BY epic_decisions.time, epic_decisions.epic, epic_decisions.seq;

-- name: ListSessionEpicDecisions :many
SELECT epic_decisions.*, epics.title FROM epic_decisions
JOIN epics ON epics.id = epic_decisions.epic
WHERE epic_decisions.recipient = CAST(sqlc.arg(session) AS TEXT)
ORDER BY epic_decisions.time, epic_decisions.epic, epic_decisions.seq;

-- name: InsertEpicAction :exec
INSERT INTO epic_actions (epic, seq, kind, maker, maker_session, from_session, to_session, recipient, at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: MaxEpicActionSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) FROM epic_actions WHERE epic = $1;

-- name: ListEpicActions :many
SELECT * FROM epic_actions WHERE epic = $1 ORDER BY seq;

-- name: ListAddressedEpicActions :many
SELECT epic_actions.*, epics.title FROM epic_actions
JOIN epics ON epics.id = epic_actions.epic
WHERE epic_actions.recipient != '' OR epic_actions.kind = 'move'
ORDER BY epic_actions.at, epic_actions.epic, epic_actions.seq;

-- name: ListSessionEpicActions :many
SELECT epic_actions.*, epics.title FROM epic_actions
JOIN epics ON epics.id = epic_actions.epic
WHERE epic_actions.recipient = CAST(sqlc.arg(session) AS TEXT)
    OR (epic_actions.kind = 'move' AND (epic_actions.from_session = CAST(sqlc.arg(session) AS TEXT)
        OR epic_actions.to_session = CAST(sqlc.arg(session) AS TEXT)))
ORDER BY epic_actions.at, epic_actions.epic, epic_actions.seq;

-- name: SetEpicSteerer :exec
UPDATE epics SET steerer = $1 WHERE id = $2;

-- name: SetEpicReleaseTag :exec
UPDATE epics SET release_tag = $1 WHERE id = $2;

-- name: SetEpicReleaseThen :exec
UPDATE epics SET release_then = $1 WHERE id = $2;

-- name: ListEpicPlanStates :many
SELECT epics.id, epics.paused, epics.parked, epics.park_class,
    CAST((EXISTS (SELECT 1 FROM epic_turns WHERE epic_turns.epic = epics.id AND epic_turns.state = 'running'))::integer AS BIGINT) AS running,
    CAST((SELECT COUNT(*) FROM epic_triggers WHERE epic_triggers.epic = epics.id AND epic_triggers.state = 'pending') AS BIGINT) AS pending
FROM epics
WHERE EXISTS (SELECT 1 FROM epic_triggers WHERE epic_triggers.epic = epics.id AND epic_triggers.state = 'pending')
ORDER BY epics.id;

-- name: CountEpicTriggers :one
SELECT CAST(COUNT(*) AS BIGINT) FROM epic_triggers WHERE epic = $1;

-- name: CountPendingEpicTriggers :one
SELECT CAST(COUNT(*) AS BIGINT) FROM epic_triggers WHERE epic = $1 AND state = 'pending';

-- name: CountRunningEpicTurns :one
SELECT CAST(COUNT(*) AS BIGINT) FROM epic_turns WHERE epic = $1 AND state = 'running';

-- name: MaxEpicTurnSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) FROM epic_turns WHERE epic = $1;

-- name: InsertEpicTurn :exec
INSERT INTO epic_turns (epic, seq, state, seen, started) VALUES ($1, $2, 'running', $3, $4);

-- name: ClaimEpicTriggers :exec
UPDATE epic_triggers SET state = 'claimed', turn = $1 WHERE epic = $2 AND state = 'pending';

-- name: SetEpicTurnStep :execrows
UPDATE epic_turns SET step = $1 WHERE epic = $2 AND seq = $3 AND state = 'running';

-- name: SetEpicTurnStop :exec
UPDATE epic_turns SET stop = 1 WHERE epic = $1 AND seq = $2 AND state = 'running';

-- name: GetEpicTurnStop :one
SELECT stop FROM epic_turns WHERE epic = $1 AND seq = $2;

-- name: CompleteEpicTurn :execrows
UPDATE epic_turns SET state = 'succeeded', outline = $1, outcome = $2, ended = $3 WHERE epic = $4 AND seq = $5 AND state = 'running';

-- name: InsertEpicTurnDecision :exec
INSERT INTO epic_turn_decisions (epic, turn, position, text) VALUES ($1, $2, $3, $4);

-- name: MaxEpicTaskSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) FROM epic_tasks WHERE epic = $1;

-- name: InsertEpicTask :exec
INSERT INTO epic_tasks (epic, seq, turn, title, deliverable, gate, evidence, status, depends_on, kind, revises,
    writer, writer_reason, additional_evidence)
VALUES ($1, $2, $3, $4, $5, $6, $7, 'open', $8, $9, $10, $11, $12, $13);

-- name: InsertEpicTaskFile :exec
INSERT INTO epic_task_files (epic, task, position, path) VALUES ($1, $2, $3, $4);

-- name: DeleteEpicTaskFile :exec
DELETE FROM epic_task_files WHERE epic = $1 AND task = $2 AND path = $3;

-- name: InsertEpicTaskRequirement :exec
INSERT INTO epic_task_requirements (epic, task, position, requirement) VALUES ($1, $2, $3, $4);

-- name: DeleteEpicTaskRequirements :exec
DELETE FROM epic_task_requirements WHERE epic = $1 AND task = $2;

-- name: InsertEpicTaskContribute :exec
INSERT INTO epic_task_contributes (epic, task, position, requirement) VALUES ($1, $2, $3, $4);

-- name: InsertEpicTaskTestChange :exec
INSERT INTO epic_task_test_changes (epic, task, position, path) VALUES ($1, $2, $3, $4);

-- name: SetEpicTaskBuild :execrows
UPDATE epic_tasks
SET stage = sqlc.arg(to_stage), base = sqlc.arg(to_base), attempt = sqlc.arg(to_attempt),
    rerun = sqlc.arg(to_rerun), no_verdicts = sqlc.arg(to_no_verdicts), held = sqlc.arg(to_held),
    step = sqlc.arg(to_step), red_run = sqlc.arg(to_red_run), green_run = sqlc.arg(to_green_run),
    proof_pos = sqlc.arg(to_proof_pos), proof_runs = sqlc.arg(to_proof_runs),
    revision = sqlc.arg(to_revision), failure = sqlc.arg(to_failure), review = sqlc.arg(to_review),
    refs = sqlc.arg(to_refs), gate_pos = sqlc.arg(to_gate_pos), finding_pos = sqlc.arg(to_finding_pos),
    guard = sqlc.arg(to_guard), decisions = sqlc.arg(to_decisions), after_tasks = sqlc.arg(to_after_tasks),
    question = sqlc.arg(to_question), decided = sqlc.arg(to_decided)
WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq) AND status = 'open'
  AND stage = sqlc.arg(from_stage) AND base = sqlc.arg(from_base) AND attempt = sqlc.arg(from_attempt)
  AND rerun = sqlc.arg(from_rerun) AND no_verdicts = sqlc.arg(from_no_verdicts) AND held = sqlc.arg(from_held)
  AND step = sqlc.arg(from_step) AND red_run = sqlc.arg(from_red_run) AND green_run = sqlc.arg(from_green_run)
  AND proof_pos = sqlc.arg(from_proof_pos) AND proof_runs = sqlc.arg(from_proof_runs)
  AND revision = sqlc.arg(from_revision) AND failure = sqlc.arg(from_failure) AND review = sqlc.arg(from_review)
  AND refs = sqlc.arg(from_refs) AND gate_pos = sqlc.arg(from_gate_pos) AND finding_pos = sqlc.arg(from_finding_pos)
  AND guard = sqlc.arg(from_guard) AND decisions = sqlc.arg(from_decisions)
  AND after_tasks = sqlc.arg(from_after_tasks) AND question = sqlc.arg(from_question)
  AND decided = sqlc.arg(from_decided);

-- name: SetEpicTaskStatus :exec
UPDATE epic_tasks SET status = sqlc.arg(status) WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: SetEpicTaskNeedsFiles :exec
UPDATE epic_tasks SET needs_files = sqlc.arg(needs_files) WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: SetEpicTaskGateChanges :exec
UPDATE epic_tasks SET gate_changes = sqlc.arg(gate_changes) WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: SetEpicTaskDeclaredFiles :exec
UPDATE epic_tasks SET declared_files = sqlc.arg(declared_files) WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: SetEpicTaskFault :exec
UPDATE epic_tasks SET fault = sqlc.arg(fault) WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: ClaimEpicTaskBatch :exec
UPDATE epic_tasks SET batch = sqlc.arg(batch)
WHERE epic_tasks.epic = sqlc.arg(epic) AND epic_tasks.seq = sqlc.arg(seq) AND epic_tasks.status = 'done' AND (
    epic_tasks.batch = '' OR epic_tasks.batch = sqlc.arg(batch) OR epic_tasks.batch IN (
        SELECT runs.path FROM epic_node_runs AS runs
        WHERE runs.epic = sqlc.arg(epic) AND runs.kind = 'integrate' AND runs.state = 'ended' AND runs.outcome = 'failed'
    )
);

-- name: SetEpicTaskSplitFrom :exec
UPDATE epic_tasks SET split_from = sqlc.arg(split_from) WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: SetEpicTaskDependsOn :exec
UPDATE epic_tasks SET depends_on = sqlc.arg(depends_on) WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: InsertEpicTaskReview :exec
INSERT INTO epic_task_reviews (epic, task, generation, attempt, position, gate, step, verdict)
VALUES (
    sqlc.arg(epic), sqlc.arg(task),
    (SELECT tasks.generation FROM epic_tasks AS tasks WHERE tasks.epic = sqlc.arg(epic) AND tasks.seq = sqlc.arg(task)),
    sqlc.arg(attempt), sqlc.arg(position), sqlc.arg(gate), sqlc.arg(step), sqlc.arg(verdict)
);

-- name: InsertEpicTaskFinding :exec
INSERT INTO epic_task_findings (epic, task, generation, attempt, review, position, id, claim, citation, location,
                                evidence, verify_by, step, result, reason, unverified)
VALUES (
    sqlc.arg(epic), sqlc.arg(task),
    (SELECT tasks.generation FROM epic_tasks AS tasks WHERE tasks.epic = sqlc.arg(epic) AND tasks.seq = sqlc.arg(task)),
    sqlc.arg(attempt), sqlc.arg(review), sqlc.arg(position), sqlc.arg(id), sqlc.arg(claim), sqlc.arg(citation),
    sqlc.arg(location), sqlc.arg(evidence), sqlc.arg(verify_by), sqlc.arg(step), sqlc.arg(result), sqlc.arg(reason),
    sqlc.arg(unverified)
);

-- name: InsertEpicReviewer :exec
INSERT INTO epic_reviewers (epic, position, name, enabled, stage, must, must_not, prompt, agent, model, tools, effort,
                            limit_seconds, verify, gate_output, harness)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16);

-- name: ListEpicReviewers :many
SELECT * FROM epic_reviewers WHERE epic = $1 ORDER BY position;

-- name: SetEpicTaskFindingResult :execrows
UPDATE epic_task_findings
SET step = sqlc.arg(step), result = sqlc.arg(result), reason = sqlc.arg(reason)
WHERE epic_task_findings.epic = sqlc.arg(epic) AND epic_task_findings.task = sqlc.arg(task)
  AND epic_task_findings.attempt = sqlc.arg(attempt) AND epic_task_findings.review = sqlc.arg(review)
  AND epic_task_findings.position = sqlc.arg(position) AND epic_task_findings.result = ''
  AND epic_task_findings.generation = (
      SELECT tasks.generation FROM epic_tasks AS tasks
      WHERE tasks.epic = epic_task_findings.epic AND tasks.seq = epic_task_findings.task
  );

-- name: MaxEpicQuestionSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) FROM epic_questions WHERE epic = $1;

-- name: InsertEpicQuestion :exec
INSERT INTO epic_questions (epic, seq, turn, text, state, label, choices, recommended, why, confidence, replaces, offers_other)
VALUES ($1, $2, $3, $4, 'open', $5, $6, $7, $8, $9, $10, $11);

-- name: ConsumeEpicTriggers :exec
UPDATE epic_triggers SET state = 'consumed' WHERE epic = $1 AND turn = $2 AND state = 'claimed';

-- name: EndEpicTurn :execrows
UPDATE epic_turns SET state = $1, reason = $2, ended = $3 WHERE epic = $4 AND seq = $5 AND state = 'running';

-- name: ReleaseEpicTriggers :exec
UPDATE epic_triggers SET state = 'pending', turn = 0 WHERE epic = $1 AND turn = $2 AND state = 'claimed';

-- name: ListRecentEpicTurnStates :many
SELECT state FROM epic_turns
WHERE epic = sqlc.arg(epic) AND state <> 'free'
  AND seq > (SELECT epics.retried FROM epics WHERE epics.id = sqlc.arg(epic))
ORDER BY seq DESC LIMIT 3;

-- name: SetEpicParked :execrows
UPDATE epics SET parked = $1, park_class = $2 WHERE id = $3;

-- name: PauseEpic :exec
UPDATE epics SET paused = 1 WHERE id = $1;

-- name: SetEpicPauseSource :exec
UPDATE epics SET pause_source = $1 WHERE id = $2;

-- name: ResumeEpic :exec
UPDATE epics SET paused = 0, pause_source = '' WHERE id = $1;

-- name: RetryEpic :exec
UPDATE epics SET parked = '', park_class = '', retried = $1 WHERE id = $2;

-- name: GrantEpicParkedLoops :exec
UPDATE epic_node_runs SET state = 'running', granted = granted + 1
WHERE epic = $1 AND kind = 'loop' AND state = 'parked';

-- name: ListEpicTurns :many
SELECT * FROM epic_turns WHERE epic = $1 ORDER BY seq;

-- name: ListRunningEpicTurns :many
SELECT * FROM epic_turns WHERE state = 'running' ORDER BY epic, seq;

-- name: GetRunningEpicTurn :one
SELECT * FROM epic_turns WHERE epic = $1 AND state = 'running';

-- name: ListEpicTurnDecisionsOf :many
SELECT * FROM epic_turn_decisions WHERE epic = $1 AND turn = $2 ORDER BY position;

-- name: ListEpicTasks :many
SELECT * FROM epic_tasks WHERE epic = $1 ORDER BY seq;

-- name: ListEpicTaskFiles :many
SELECT * FROM epic_task_files WHERE epic = $1 ORDER BY task, position;

-- name: ListEpicTaskRequirements :many
SELECT * FROM epic_task_requirements WHERE epic = $1 ORDER BY task, position;

-- name: ListEpicTaskContributes :many
SELECT * FROM epic_task_contributes WHERE epic = $1 ORDER BY task, position;

-- name: ListEpicTaskTestChanges :many
SELECT * FROM epic_task_test_changes WHERE epic = $1 ORDER BY task, position;

-- name: ListEpicTaskReviews :many
SELECT * FROM epic_task_reviews AS reviews
WHERE reviews.epic = $1 AND reviews.generation = (
    SELECT tasks.generation FROM epic_tasks AS tasks WHERE tasks.epic = reviews.epic AND tasks.seq = reviews.task
)
ORDER BY reviews.task, reviews.attempt, reviews.position;

-- name: ListEpicTaskFindings :many
SELECT * FROM epic_task_findings AS findings
WHERE findings.epic = $1 AND findings.generation = (
    SELECT tasks.generation FROM epic_tasks AS tasks WHERE tasks.epic = findings.epic AND tasks.seq = findings.task
)
ORDER BY findings.task, findings.attempt, findings.review, findings.position;

-- name: InsertEpicTaskVersion :exec
INSERT INTO epic_task_versions (
    epic, task, version, source, decision, step, reason, deliverable, files, test_changes, gate, evidence,
    state, created, settled, writer, writer_reason
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17);

-- name: SettleEpicTaskVersion :execrows
UPDATE epic_task_versions SET state = $1, red_run = $2, refusal = $3, settled = $4
WHERE epic = $5 AND task = $6 AND version = $7 AND state = 'checking';

-- name: ListEpicTaskVersions :many
SELECT * FROM epic_task_versions WHERE epic = $1 ORDER BY task, version;

-- name: MaxEpicTaskVersion :one
SELECT CAST(COALESCE(MAX(version), 1) AS BIGINT) FROM epic_task_versions WHERE epic = $1 AND task = $2;

-- name: InsertEpicTaskRung :execrows
INSERT INTO epic_task_rungs (epic, task, generation, rung, kind, moved_by, cause, gate, assertion, step, created)
VALUES (
    sqlc.arg(epic), sqlc.arg(task),
    (SELECT tasks.generation FROM epic_tasks AS tasks WHERE tasks.epic = sqlc.arg(epic) AND tasks.seq = sqlc.arg(task)),
    sqlc.arg(rung), sqlc.arg(kind), sqlc.arg(moved_by), sqlc.arg(cause), sqlc.arg(gate), sqlc.arg(assertion),
    sqlc.arg(step), sqlc.arg(created)
)
ON CONFLICT (epic, task, generation, rung) DO NOTHING;

-- name: InsertEpicTaskRungOutcome :execrows
INSERT INTO epic_task_rung_outcomes (epic, task, generation, rung, outcome, reason, ended, tree, signature,
    moved_by, gate, assertion, step)
VALUES (
    sqlc.arg(epic), sqlc.arg(task),
    (SELECT tasks.generation FROM epic_tasks AS tasks WHERE tasks.epic = sqlc.arg(epic) AND tasks.seq = sqlc.arg(task)),
    sqlc.arg(rung), sqlc.arg(outcome), sqlc.arg(reason), sqlc.arg(ended), sqlc.arg(tree), sqlc.arg(signature),
    sqlc.arg(moved_by), sqlc.arg(gate), sqlc.arg(assertion), sqlc.arg(step)
)
ON CONFLICT (epic, task, generation, rung) DO NOTHING;

-- name: GetEpicTaskRungOutcome :one
SELECT outcomes.moved_by, outcomes.reason, outcomes.gate, outcomes.step
FROM epic_task_rung_outcomes AS outcomes
WHERE outcomes.epic = sqlc.arg(epic) AND outcomes.task = sqlc.arg(task) AND outcomes.rung = sqlc.arg(rung)
    AND outcomes.generation = (
        SELECT tasks.generation FROM epic_tasks AS tasks WHERE tasks.epic = sqlc.arg(epic) AND tasks.seq = sqlc.arg(task)
    );

-- name: SetEpicTaskRungGap :execrows
INSERT INTO epic_task_rung_outcomes (epic, task, generation, rung, outcome, reason, ended)
VALUES (
    sqlc.arg(epic), sqlc.arg(task),
    (SELECT tasks.generation FROM epic_tasks AS tasks WHERE tasks.epic = sqlc.arg(epic) AND tasks.seq = sqlc.arg(task)),
    sqlc.arg(rung), 'gap', sqlc.arg(reason), sqlc.arg(ended)
)
ON CONFLICT (epic, task, generation, rung) DO UPDATE
    SET outcome = excluded.outcome, reason = excluded.reason, ended = excluded.ended;

-- name: ListEpicTaskRungs :many
SELECT rungs.epic, rungs.task, rungs.rung, rungs.kind, rungs.moved_by, rungs.cause, rungs.gate, rungs.assertion,
       rungs.step, rungs.created, outcomes.outcome, outcomes.reason, outcomes.ended, outcomes.tree, outcomes.signature
FROM epic_task_rungs AS rungs
LEFT JOIN epic_task_rung_outcomes AS outcomes
    ON outcomes.epic = rungs.epic AND outcomes.task = rungs.task AND outcomes.generation = rungs.generation
        AND outcomes.rung = rungs.rung
WHERE rungs.epic = $1 AND rungs.generation = (
    SELECT tasks.generation FROM epic_tasks AS tasks WHERE tasks.epic = rungs.epic AND tasks.seq = rungs.task
)
ORDER BY rungs.task, rungs.rung;

-- name: InsertEpicTaskRefused :exec
INSERT INTO epic_task_refused (epic, task, path, decision, created) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (epic, task, path) DO NOTHING;

-- name: DeleteEpicTaskRefused :exec
DELETE FROM epic_task_refused WHERE epic = $1 AND task = $2 AND path = $3;

-- name: ListEpicTaskRefused :many
SELECT * FROM epic_task_refused WHERE epic = $1 ORDER BY task, created, path;

-- name: SetDeliveryAttention :exec
INSERT INTO delivery_attention (contract, generation, state, snapshot, words, at)
VALUES ($1, 1, $2, $3, $4, $5)
ON CONFLICT(contract) DO UPDATE SET generation=delivery_attention.generation+1,
    state=excluded.state, snapshot=excluded.snapshot, words=excluded.words, at=excluded.at
WHERE delivery_attention.state<>excluded.state OR delivery_attention.snapshot<>excluded.snapshot
    OR delivery_attention.words<>excluded.words;

-- name: ListDeliveryAttention :many
-- Resolve the working conversation and its marks together. Keep the hold's
-- Change and digest in its event id so existing receipts still apply.
WITH attention AS (
    SELECT a.design, d.contract, d.words, d.at, CAST('' AS TEXT) AS held, d.state,
        CAST('delivery:' || d.contract || ':' || d.generation AS TEXT) AS event
    FROM delivery_attention d JOIN delivery_agreements a ON a.contract=d.contract
    WHERE d.words<>''
    UNION ALL
    SELECT a.design, c.contract, h.told, h.told_at, h.epic, d.state,
        'delivery:' || c.contract || ':' || h.generation || ':' || h.epic || ':' ||
            encode(sha256(convert_to(h.told,'UTF8')), 'hex')
    FROM delivery_holds h JOIN epics e ON e.id=h.epic
    JOIN delivery_changes c ON c.change_id=h.epic AND c.revision=h.revision
    JOIN delivery_agreements a ON a.contract=c.contract
    JOIN delivery_attention d ON d.contract=c.contract
    WHERE e.phase='held' AND e.paused=0 AND h.told<>'' AND d.state='active'
        AND h.revision=(SELECT MAX(p.revision) FROM delivery_plans p WHERE p.contract=c.contract)
)
SELECT a.design, a.contract, a.words, a.at, a.held, a.state, a.event,
    s.id, s.kind, s.server, s.pane, s.state AS session_state, s.held AS session_held
FROM attention a
LEFT JOIN LATERAL (
    SELECT c.session FROM design_conversations c WHERE c.design=a.design ORDER BY c.seq DESC LIMIT 1
) latest ON true
LEFT JOIN designs g ON g.id=a.design
JOIN sessions s ON s.id=COALESCE(latest.session, g.conversation,
    (SELECT v.writer FROM contract_versions v WHERE v.contract=a.design AND v.version=1
        AND NOT EXISTS (SELECT 1 FROM design_contracts m WHERE m.contract=v.contract))
)
WHERE NOT EXISTS (SELECT 1 FROM caller_events e WHERE e.event=a.event AND e.session=s.id)
ORDER BY a.at, a.design, a.held;

-- name: ListDeliveryPeers :many
SELECT member.contract, member.revision, member.version, CAST(COALESCE(execution.phase, '') AS TEXT) AS phase
FROM delivery_changes AS completed
JOIN delivery_changes AS member ON member.contract = completed.contract AND member.revision = completed.revision
LEFT JOIN epics AS execution ON execution.id = member.change_id
WHERE completed.change_id = $1
  AND completed.revision = (SELECT MAX(p.revision) FROM delivery_plans AS p WHERE p.contract = completed.contract)
  AND (SELECT d.action FROM delivery_decisions AS d WHERE d.contract = completed.contract ORDER BY d.seq DESC LIMIT 1) <> 'ask';

-- name: MaxEpicTellSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) FROM epic_tells WHERE epic = $1;

-- name: InsertEpicTell :exec
INSERT INTO epic_tells (epic, seq, text, at, told, audience) VALUES ($1, $2, $3, $4, 0, $5);

-- name: InsertEpicQuestionTell :exec
INSERT INTO epic_tells (epic, seq, text, at, told, question) VALUES ($1, $2, $3, $4, 0, $5);

-- name: ListEpicTells :many
SELECT * FROM epic_tells WHERE epic = $1 ORDER BY seq;

-- name: MarkEpicTellTold :execrows
UPDATE epic_tells SET told = 1 WHERE epic = $1 AND seq = $2;

-- name: ListUndeliveredEpicTells :many
SELECT epic_tells.epic, epics.title, epic_tells.seq, epic_tells.text, epic_tells.at, epic_tells.question,
    epic_tells.audience
FROM epic_tells JOIN epics ON epics.id = epic_tells.epic
WHERE epic_tells.steerer_delivered = 0
ORDER BY epic_tells.epic, epic_tells.seq;

-- name: MarkEpicTellSteererDelivered :execrows
UPDATE epic_tells SET steerer_delivered = 1 WHERE epic = $1 AND seq = $2;

-- name: InsertDeliveredEpicTell :exec
INSERT INTO epic_tells (epic, seq, text, at, told, steerer_delivered) VALUES ($1, $2, $3, $4, 0, 1);

-- name: InsertToldEpicTell :exec
INSERT INTO epic_tells (epic, seq, text, at, told, steerer_delivered) VALUES ($1, $2, $3, $4, 1, 0);

-- name: LatestEpicStall :one
SELECT * FROM epic_stalls WHERE epic = $1 ORDER BY seq DESC LIMIT 1;

-- name: InsertEpicStall :exec
INSERT INTO epic_stalls (epic, seq, at, tasks, runs, actions, parked, park, base, halted)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: ListEpicStallsOfPark :many
SELECT * FROM epic_stalls WHERE epic = $1 AND park = $2 ORDER BY seq;

-- name: CountEpicStallMark :one
SELECT
    CAST((SELECT COUNT(*) FROM epic_tasks WHERE epic_tasks.epic = sqlc.arg(epic)) AS BIGINT) AS tasks,
    CAST((SELECT COUNT(*) + COALESCE(SUM(epic_node_runs.attempt), 0) FROM epic_node_runs
        WHERE epic_node_runs.epic = sqlc.arg(epic)) AS BIGINT) AS runs,
    CAST((SELECT COUNT(*) FROM planner_actions WHERE planner_actions.epic = sqlc.arg(epic))
        + (SELECT COUNT(*) FROM epic_actions WHERE epic_actions.epic = sqlc.arg(epic)) AS BIGINT) AS actions,
    CAST((SELECT COALESCE(MAX(epic_parks.seq), 0) FROM epic_parks WHERE epic_parks.epic = sqlc.arg(epic)) AS BIGINT)
        AS park,
    CAST((SELECT epics.stored_base FROM epics WHERE epics.id = sqlc.arg(epic)) AS TEXT) AS base;

-- name: ListEpicQuestions :many
SELECT * FROM epic_questions WHERE epic = $1 ORDER BY seq;

-- name: ListOpenEpicQuestions :many
SELECT * FROM epic_questions WHERE epic = $1 AND state = 'open' ORDER BY seq;

-- name: GetEpicQuestion :one
SELECT * FROM epic_questions WHERE epic = $1 AND seq = $2;

-- name: InsertEpicParkQuestionRun :exec
INSERT INTO epic_park_question_runs (epic, question, path) VALUES ($1, $2, $3);

-- name: GetEpicParkQuestionRun :one
SELECT path FROM epic_park_question_runs WHERE epic = $1 AND question = $2;

-- name: SetEpicQuestionAnswered :exec
UPDATE epic_questions SET state = 'answered', choice = $1 WHERE epic = $2 AND seq = $3;

-- name: SetEpicQuestionReplaced :execrows
UPDATE epic_questions SET state = 'replaced', replaced_by = $1 WHERE epic = $2 AND seq = $3 AND state = 'open';

-- name: SetEpicQuestionOvertaken :execrows
UPDATE epic_questions SET state = 'overtaken' WHERE epic = $1 AND seq = $2 AND state = 'open';

-- name: InsertEpicQuestionCall :exec
INSERT INTO epic_question_calls (epic, question, turn, call, reason) VALUES ($1, $2, $3, $4, $5);

-- name: ListEpicQuestionCalls :many
SELECT * FROM epic_question_calls WHERE epic = $1 ORDER BY question, turn;

-- name: EscalateEpicQuestion :execrows
UPDATE epic_questions SET escalated = $1, escalation_reason = $2, escalation_maker = $3, escalation_session = $4
WHERE epic = $5 AND seq = $6 AND state = 'open' AND escalated = 0;

-- name: SetEpicQuestionEscalationTold :execrows
UPDATE epic_questions SET escalation_told = 1 WHERE epic = $1 AND seq = $2;

-- name: ListOpenEpicParkQuestions :many
SELECT * FROM epic_questions WHERE epic = $1 AND state = 'open' AND turn = 0 AND label = 'park' ORDER BY seq;

-- name: ListEpicQuestionFollows :many
SELECT label, CAST(COUNT(*) AS BIGINT) AS answered,
    CAST(SUM(CASE WHEN choice = recommended THEN 1 ELSE 0 END) AS BIGINT) AS followed
FROM epic_questions
WHERE label <> '' AND recommended <> '' AND state = 'answered'
GROUP BY label ORDER BY label;

-- name: ListEpicTurnTriggers :many
SELECT * FROM epic_triggers WHERE epic = $1 AND turn = $2 ORDER BY id;

-- name: ListEpicTriggers :many
SELECT * FROM epic_triggers WHERE epic = $1 ORDER BY created, id;

-- name: ListAttentionEpics :many
-- Each listed Change costs several reads per pass. One with no planner turn is
-- listed only while the owner or its steerer is owed something, so a directly
-- assigned Change that has shipped drops out.
SELECT epics.id FROM epics
WHERE EXISTS (SELECT 1 FROM epic_turns WHERE epic_turns.epic = epics.id)
   OR EXISTS (SELECT 1 FROM epic_tells WHERE epic_tells.epic = epics.id AND epic_tells.told = 0)
   OR EXISTS (SELECT 1 FROM epic_questions WHERE epic_questions.epic = epics.id AND epic_questions.state = 'open')
   OR epics.id IN (
       SELECT due_resumes.target FROM due_resumes
       WHERE due_resumes.state = 'due' AND due_resumes.stuck = 1 AND due_resumes.kind = 'epic')
   OR epics.id IN (
       SELECT steps.epic FROM due_resumes JOIN steps ON steps.id = due_resumes.target
       WHERE due_resumes.state = 'due' AND due_resumes.stuck = 1 AND due_resumes.kind = 'step')
   -- A discarded prompt of a release stop is sent again while the release is stopped (releaseStopNotice).
   OR (epics.phase = 'stopped' AND epics.park_class = 'release_step')
   -- The steerer has not been sent the phase (EpicPhaseEventKind, EpicPhaseEvent). A stopped one is sent nothing.
   OR (epics.phase IN ('released', 'stopped', 'ended_with_gaps', 'done')
       AND EXISTS (SELECT 1 FROM sessions WHERE sessions.id = epics.steerer AND sessions.state <> 'stopped')
       AND NOT EXISTS (
           SELECT 1 FROM caller_events
           WHERE caller_events.event = 'epic:' || epics.id || ':' || epics.phase
               AND caller_events.session = epics.steerer))
   -- A notice is out that a pass clears once nothing is needed. With no turn, a tell for the owner is always a need, so
   -- the pass never clears that Change's notice.
   OR ((EXISTS (SELECT 1 FROM pending_notices WHERE pending_notices.epic = epics.id)
           OR EXISTS (
               SELECT 1 FROM notice_history
               WHERE notice_history.host = '' AND notice_history.pane = '' AND notice_history.session = ''
                   AND notice_history.epic = epics.id AND notice_history.alert_id <> '' AND notice_history.cleared = 0))
       AND NOT EXISTS (
           SELECT 1 FROM epic_tells WHERE epic_tells.epic = epics.id AND epic_tells.audience = 'owner'))
ORDER BY epics.id;

-- name: GetLatestEndedEpicTurn :one
SELECT * FROM epic_turns WHERE epic = $1 AND state <> 'running' ORDER BY seq DESC LIMIT 1;

-- name: CountEpicQuestionsOfTurn :one
SELECT CAST(COUNT(*) AS BIGINT) FROM epic_questions WHERE epic = $1 AND turn = $2;

-- name: MarkEpicTurnTold :execrows
UPDATE epic_turns SET told = 1 WHERE epic = $1 AND seq = $2;

-- name: SetEpicTurnResets :exec
UPDATE epic_turns SET resets = $1 WHERE epic = $2 AND seq = $3;

-- name: UpsertEngineRateLimit :exec
INSERT INTO engine_rate_limits (session_id, status, kind, resets_at, at) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (session_id)
DO UPDATE SET status = excluded.status, kind = excluded.kind, resets_at = excluded.resets_at, at = excluded.at;

-- name: DeleteEngineRateLimit :exec
DELETE FROM engine_rate_limits WHERE session_id = $1;

-- name: GetEngineRateLimit :one
SELECT * FROM engine_rate_limits WHERE session_id = $1;

-- name: GetStepRateLimit :one
SELECT * FROM engine_rate_limits
WHERE engine_rate_limits.session_id = sqlc.arg(id) AND engine_rate_limits.status = 'rejected'
  AND engine_rate_limits.at >= COALESCE((
      SELECT prompts.at FROM events AS prompts
      WHERE prompts.session_id = sqlc.arg(id) AND prompts.kind = 'engine_prompt'
      ORDER BY prompts.seq DESC
      LIMIT 1
  ), 0);

-- name: InsertEvidenceRun :exec
INSERT INTO evidence_runs (id, epic, item, revision, phase, source, state, spec, created, retried)
VALUES (sqlc.arg(id), sqlc.arg(epic), sqlc.arg(item), sqlc.arg(revision), sqlc.arg(phase), sqlc.arg(source),
    COALESCE(NULLIF(CAST(sqlc.arg(state) AS TEXT), ''), 'waiting'), sqlc.arg(spec), sqlc.arg(created),
    sqlc.arg(retried));

-- name: GetEvidenceRunState :one
SELECT state FROM evidence_runs WHERE id = $1;

-- name: RecordEvidenceRunCapture :exec
UPDATE evidence_runs SET exit = $1, timed_out = $2, not_captured = $3, log_hash = $4, log_bytes = $5, stderr_hash = $6,
    stderr_bytes = $7, state = $8, ended = $9
WHERE id = $10;

-- name: InsertEvidenceArtifact :exec
INSERT INTO evidence_artifacts (run, position, path, state, hash, blob, size) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: ListEvidenceArtifacts :many
SELECT * FROM evidence_artifacts WHERE run = $1 ORDER BY position;

-- name: ListEpicEvidenceArtifacts :many
SELECT * FROM evidence_artifacts
WHERE run IN (SELECT evidence_runs.id FROM evidence_runs WHERE evidence_runs.epic = $1)
ORDER BY run, position;

-- name: ListOpenEvidenceArtifacts :many
SELECT a.* FROM evidence_runs AS r
CROSS JOIN LATERAL (
    SELECT * FROM evidence_artifacts AS artifact WHERE artifact.run = r.id OFFSET 0
) AS a
WHERE r.state <> 'ended'
ORDER BY a.run, a.position;

-- name: SetEvidenceRunJudge :exec
UPDATE evidence_runs SET judge_step = $1, judges = judges + 1 WHERE id = $2;

-- name: RecordEvidenceRunVerdict :exec
UPDATE evidence_runs SET verdict = $1, judge_reason = $2, passed = $3, state = 'ended', ended = $4 WHERE id = $5;

-- name: GetEvidenceRun :one
SELECT * FROM evidence_runs WHERE id = $1;

-- name: ListEvidenceRuns :many
SELECT * FROM evidence_runs WHERE epic = $1 ORDER BY created, id;

-- name: ListOpenEvidenceRuns :many
SELECT * FROM evidence_runs WHERE state <> 'ended' ORDER BY created, id;

-- name: InsertEvidenceCapture :exec
INSERT INTO evidence_captures (id, epic, repository, step, role, runner, commit_sha, argv, files, limit_seconds,
    state, created)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12);

-- name: InsertEvidenceCaptureFile :exec
INSERT INTO evidence_capture_files (capture, position, path, state, hash, blob, size) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: InsertEvidenceCaptureBrief :exec
INSERT INTO evidence_capture_briefs (capture, run) VALUES ($1, $2);

-- name: GetEvidenceCapture :one
SELECT * FROM evidence_captures WHERE id = $1;

-- name: GetEvidenceCaptureState :one
SELECT state FROM evidence_captures WHERE id = $1;

-- name: SetEvidenceCaptureGrant :exec
UPDATE evidence_captures SET grant_id = $1, holder = $2, started = $3 WHERE id = $4;

-- name: RecordEvidenceCaptureEnd :exec
UPDATE evidence_captures SET exit = $1, timed_out = $2, not_captured = $3, log_hash = $4, log_bytes = $5, stderr_hash = $6,
    stderr_bytes = $7, cpu_usec = $8, peak_bytes = $9, state = 'ended', ended = $10
WHERE id = $11;

-- name: MarkEvidenceCaptureSettled :exec
UPDATE evidence_captures SET settled = 1 WHERE id = $1;

-- name: ListRunningEvidenceCaptures :many
SELECT * FROM evidence_captures WHERE state = 'running' ORDER BY created, id;

-- name: ListUnrecordedEvidenceCaptureEnds :many
SELECT * FROM evidence_captures WHERE state = 'ended' AND EXISTS (
    SELECT 1 FROM pending_work WHERE pending_work.kind = 'capture' AND pending_work.work = evidence_captures.id
    AND pending_work.ended = 0)
ORDER BY ended, id;

-- name: ListEvidenceCapturesAt :many
SELECT * FROM evidence_captures WHERE repository = $1 AND commit_sha = $2 ORDER BY created, id;

-- name: ListEvidenceCaptureFiles :many
SELECT * FROM evidence_capture_files WHERE capture = $1 ORDER BY position;

-- name: ListEvidenceCaptureBriefs :many
SELECT run FROM evidence_capture_briefs WHERE capture = $1 ORDER BY run;

-- name: AttachEvidenceRunCapture :execrows
UPDATE evidence_runs SET capture = $1, state = 'judging' WHERE id = $2 AND state IN ('waiting', 'gathering');

-- name: ListOpenEvidenceBriefs :many
SELECT * FROM evidence_runs
WHERE epic = $1 AND state IN ('waiting', 'gathering') AND source = 'captured' ORDER BY created, id;

-- name: ListEpicsWithWaitingBriefs :many
SELECT DISTINCT epic FROM evidence_runs WHERE state = 'waiting' AND source = 'captured' ORDER BY epic;

-- name: TakeEvidenceBrief :execrows
UPDATE evidence_runs SET gatherer = $1, state = 'gathering' WHERE id = $2 AND state = 'waiting';

-- name: ListUnansweredBriefsOfGatherer :many
SELECT * FROM evidence_runs
WHERE gatherer = $1 AND state = 'gathering' AND NOT EXISTS (
    SELECT 1 FROM evidence_capture_briefs b JOIN evidence_captures c ON c.id = b.capture
    WHERE b.run = evidence_runs.id AND c.state = 'running')
ORDER BY created, id;

-- name: ListUnservedBriefsOfGatherer :many
SELECT * FROM evidence_runs
WHERE gatherer = $1 AND state = 'gathering' AND NOT EXISTS (
    SELECT 1 FROM evidence_capture_briefs b JOIN evidence_captures c ON c.id = b.capture
    WHERE b.run = evidence_runs.id AND (c.state = 'running' OR (c.settled = 0 AND EXISTS (
        SELECT 1 FROM pending_work AS w WHERE w.kind = 'capture' AND w.work = c.id AND w.ended = 0))))
ORDER BY created, id;

-- name: ListUnservedEpicBriefs :many
SELECT r.id, r.item, r.phase, r.revision, r.gatherer, CAST(COALESCE(g.step, '') AS TEXT) AS gatherer_step,
    CAST(COALESCE(g.end_reason, '') AS TEXT) AS gatherer_end
FROM evidence_runs r LEFT JOIN evidence_gatherers g ON g.step = r.gatherer
WHERE r.epic = $1 AND r.state = 'gathering' AND (g.step IS NULL OR g.ended != 0) AND NOT EXISTS (
    SELECT 1 FROM evidence_capture_briefs b JOIN evidence_captures c ON c.id = b.capture
    WHERE b.run = r.id AND (c.state = 'running' OR (c.settled = 0 AND EXISTS (
        SELECT 1 FROM pending_work AS w WHERE w.kind = 'capture' AND w.work = c.id AND w.ended = 0))))
ORDER BY r.created, r.id;

-- name: ListWaitingBriefsPastFailedStart :many
SELECT r.id, r.item, r.phase, r.revision, f.at AS failed_at, f.reason AS failure
FROM evidence_runs r JOIN evidence_gatherer_failures f ON f.epic = r.epic
WHERE r.epic = $1 AND r.state = 'waiting' AND r.source = 'captured' AND r.created < f.at AND NOT EXISTS (
    SELECT 1 FROM evidence_gatherers g WHERE g.epic = r.epic AND g.ended = 0)
ORDER BY r.created, r.id;

-- name: ListUnjudgedEpicRuns :many
SELECT r.id, r.item, r.phase, r.revision
FROM evidence_runs r
WHERE r.epic = $1 AND r.state = 'judging' AND NOT EXISTS (
    SELECT 1 FROM steps s WHERE s.id = r.judge_step AND s.end_value = '' OFFSET 0)
ORDER BY r.created, r.id;

-- name: UpsertEvidenceGathererFailure :exec
INSERT INTO evidence_gatherer_failures (epic, at, reason) VALUES ($1, $2, $3)
ON CONFLICT (epic) DO UPDATE SET at = excluded.at, reason = excluded.reason;

-- name: DeleteEvidenceGathererFailure :exec
DELETE FROM evidence_gatherer_failures WHERE epic = $1;

-- name: ListOpenBriefsOfCapture :many
SELECT * FROM evidence_runs
WHERE id IN (SELECT b.run FROM evidence_capture_briefs b WHERE b.capture = $1) AND state IN ('waiting', 'gathering')
ORDER BY created, id;

-- name: CountRunningCapturesOfBrief :one
SELECT COUNT(*) FROM evidence_capture_briefs b JOIN evidence_captures c ON c.id = b.capture
WHERE b.run = $1 AND c.state = 'running';

-- name: ReleaseEvidenceBrief :execrows
UPDATE evidence_runs SET gatherer = '', state = 'waiting'
WHERE id = $1 AND state = 'gathering';

-- name: StartEvidenceGatherer :one
INSERT INTO evidence_gatherers (epic, seq, step, started)
VALUES (sqlc.arg(epic),
    (SELECT COALESCE(MAX(seq), 0) + 1 FROM evidence_gatherers WHERE epic = sqlc.arg(epic)),
    sqlc.arg(step), sqlc.arg(started))
RETURNING *;

-- name: EndEvidenceGatherer :execrows
UPDATE evidence_gatherers SET ended = sqlc.arg(ended), end_reason = sqlc.arg(end_reason)
WHERE epic = sqlc.arg(epic) AND step = sqlc.arg(step) AND ended = 0;

-- name: GetRunningEvidenceGatherer :one
SELECT * FROM evidence_gatherers WHERE epic = $1 AND ended = 0;

-- name: ListRunningEvidenceGatherers :many
SELECT * FROM evidence_gatherers WHERE ended = 0 ORDER BY epic, seq;

-- name: GetEvidenceGathererOf :one
SELECT * FROM evidence_gatherers WHERE step = $1;

-- name: InsertEvidenceBriefGatherer :exec
INSERT INTO evidence_brief_gatherers (run, step) VALUES ($1, $2) ON CONFLICT (run, step) DO NOTHING;

-- name: ListEvidenceBriefGatherers :many
SELECT * FROM evidence_gatherers
WHERE step IN (SELECT b.step FROM evidence_brief_gatherers b WHERE b.run = $1)
ORDER BY started, seq;

-- name: MarkEvidenceGathererProgress :exec
UPDATE evidence_gatherers SET progress = 1 WHERE step = $1;

-- name: CountEvidenceCapturesOfStep :one
SELECT COUNT(*) FROM evidence_captures WHERE step = $1;

-- name: CountOpenEvidenceBriefsAt :one
SELECT COUNT(*) FROM evidence_runs
WHERE source = 'captured' AND state IN ('waiting', 'gathering')
    AND epic IN (SELECT epics.id FROM epics WHERE epics.repository = sqlc.arg(repository))
    AND revision = sqlc.arg(commit);

-- name: ListEndedCapturesOfBrief :many
SELECT * FROM evidence_captures
WHERE state = 'ended' AND id IN (SELECT b.capture FROM evidence_capture_briefs b WHERE b.run = $1)
ORDER BY ended, id;

-- name: InsertDueResume :exec
INSERT INTO due_resumes (id, kind, target, resets, state)
SELECT sqlc.arg(id), sqlc.arg(kind), sqlc.arg(target), sqlc.arg(resets), 'due'
WHERE NOT EXISTS (
    SELECT 1 FROM due_resumes
    WHERE due_resumes.kind = sqlc.arg(kind) AND due_resumes.target = sqlc.arg(target)
      AND due_resumes.resets >= sqlc.arg(resets)
);

-- name: CountProbeDueResumesOf :one
SELECT COUNT(*) FROM due_resumes WHERE kind = $1 AND target = $2 AND probe = 1;

-- name: InsertProbeDueResume :exec
INSERT INTO due_resumes (id, kind, target, resets, state, probe, since, attempt, stuck, told, account, chain)
SELECT sqlc.arg(id), sqlc.arg(kind), sqlc.arg(target), 0, 'due', 1, sqlc.arg(since), sqlc.arg(attempt),
    sqlc.arg(stuck), sqlc.arg(told), sqlc.arg(account), sqlc.arg(chain)
WHERE NOT EXISTS (
    SELECT 1 FROM due_resumes
    WHERE due_resumes.kind = sqlc.arg(kind) AND due_resumes.target = sqlc.arg(target) AND due_resumes.state = 'due'
);

-- name: GetLatestProbeDueResumeOf :one
SELECT * FROM due_resumes WHERE kind = $1 AND target = $2 AND probe = 1 ORDER BY attempt DESC LIMIT 1;

-- name: MarkProbeDueResumeBlind :exec
UPDATE due_resumes SET blind = 1, account = $1 WHERE id = $2 AND probe = 1;

-- name: ClearProbeDueResumeBlind :exec
UPDATE due_resumes SET blind = 0 WHERE kind = $1 AND target = $2 AND probe = 1 AND blind = 1;

-- name: RearmProbeDueResume :execrows
UPDATE due_resumes SET since = sqlc.arg(since), chain = GREATEST(due_resumes.chain, 1) + 1
WHERE due_resumes.id = sqlc.arg(id) AND due_resumes.probe = 1 AND due_resumes.state = 'due'
  AND due_resumes.kind = 'step'
  AND EXISTS (
    SELECT 1 FROM steps
    WHERE steps.id = due_resumes.target AND steps.end_value = '' AND steps.loop_stage = 'limited'
      AND steps.loop_limit_resets = 0
  );

-- name: ListStuckStepDueResumesWithoutEpic :many
SELECT due_resumes.* FROM due_resumes
WHERE due_resumes.state = 'due' AND due_resumes.stuck = 1 AND due_resumes.kind = 'step'
  AND due_resumes.target IN (SELECT steps.id FROM steps WHERE steps.epic = '')
ORDER BY due_resumes.target;

-- name: MarkDueResumeTold :exec
UPDATE due_resumes SET told = 1 WHERE id = $1;

-- name: ListStuckDueResumesOfEpic :many
SELECT due_resumes.* FROM due_resumes
WHERE due_resumes.state = 'due' AND due_resumes.stuck = 1 AND (
    (due_resumes.kind = 'epic' AND due_resumes.target = sqlc.arg(epic))
    OR (due_resumes.kind = 'step' AND due_resumes.target IN (SELECT steps.id FROM steps WHERE steps.epic = sqlc.arg(epic)))
)
ORDER BY due_resumes.kind, due_resumes.target;

-- name: CountOpenDueResumesOf :one
SELECT COUNT(*) FROM due_resumes WHERE kind = $1 AND target = $2 AND state = 'due';

-- name: GetDueResume :one
SELECT * FROM due_resumes WHERE id = $1;

-- name: ListDueResumes :many
SELECT * FROM due_resumes WHERE state = 'due' ORDER BY resets, id;

-- name: CloseDueResume :exec
UPDATE due_resumes SET state = 'done' WHERE id = $1;

-- name: CloseDueResumesOf :exec
UPDATE due_resumes SET state = 'done' WHERE kind = $1 AND target = $2;

-- name: InsertEpicNodeCheck :execrows
INSERT INTO epic_node_checks (id, epic, step, path, revision, argv, limit_seconds, needs, state, not_run, created, ended,
    on_controller, gate)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
ON CONFLICT (id) DO NOTHING;

-- name: GetEpicNodeCheck :one
SELECT * FROM epic_node_checks WHERE id = $1;

-- name: ListEpicNodeChecks :many
SELECT * FROM epic_node_checks WHERE epic = $1 ORDER BY created, id;

-- name: ListOrdinaryChecks :many
SELECT * FROM epic_node_checks
WHERE epic = sqlc.arg(epic) AND revision = sqlc.arg(revision)
    AND path = ANY(sqlc.arg(paths)::text[]) AND state = 'ended'
ORDER BY created, id;

-- name: ListStepNodeChecks :many
SELECT * FROM epic_node_checks WHERE step = $1 AND step != '' ORDER BY created, id;

-- name: ListOpenEpicNodeChecks :many
SELECT * FROM epic_node_checks WHERE state = 'running' AND sample = '' ORDER BY created, id;

-- name: SetEpicNodeCheckGrant :exec
UPDATE epic_node_checks SET grant_id = $1, holder = $2 WHERE id = $3 AND state = 'running' AND sample='';

-- name: EndEpicNodeCheck :exec
UPDATE epic_node_checks SET state = 'ended', exit = $1, timed_out = $2, not_run = $3, stdout = $4, stderr = $5, key_lines = $6,
    cpu_usec = $7, peak_bytes = $8, module = $9, build = $10, stopped = $11, ended = $12
WHERE id = $13 AND state = 'running' AND sample='';

-- name: InsertEpicReview :exec
INSERT INTO epic_reviews (epic, frozen) VALUES ($1, $2)
ON CONFLICT (epic) DO NOTHING;

-- name: GetEpicReview :one
SELECT * FROM epic_reviews WHERE epic = $1;

-- name: SetEpicReviewClean :exec
UPDATE epic_reviews SET clean = $1 WHERE epic = $2 AND clean = '';

-- name: InsertEpicReviewVerdict :exec
INSERT INTO epic_review_verdicts (epic, position, reviewer, step, verdict, reason) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (epic, position) DO NOTHING;

-- name: ListEpicReviewVerdicts :many
SELECT * FROM epic_review_verdicts WHERE epic = $1 ORDER BY position;

-- name: InsertEpicLedgerFinding :exec
INSERT INTO epic_ledger (epic, id, position, reviewer, finding, claim, citation, location, evidence, verify_by, step,
    result, unverified, reason)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
ON CONFLICT (epic, id) DO NOTHING;

-- name: ListEpicLedger :many
SELECT * FROM epic_ledger WHERE epic = $1 ORDER BY position;

-- name: InsertEpicReviewRound :exec
INSERT INTO epic_review_rounds (epic, round, revision, tasks, outcome) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (epic, round) DO NOTHING;

-- name: ListEpicReviewRounds :many
SELECT * FROM epic_review_rounds WHERE epic = $1 ORDER BY round;

-- name: InsertEpicClosure :exec
INSERT INTO epic_closures (epic, round, finding, step, result, reason) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (epic, round, finding) DO NOTHING;

-- name: ListEpicClosures :many
SELECT * FROM epic_closures WHERE epic = $1 ORDER BY round, finding;

-- name: InsertEpicReviewHold :execrows
INSERT INTO epic_review_holds (epic, step) VALUES ($1, $2)
ON CONFLICT (epic, step) DO NOTHING;

-- name: ListEpicReviewHolds :many
SELECT * FROM epic_review_holds WHERE epic = $1 ORDER BY step;

-- name: UpsertEpicReviewSlowdowns :exec
INSERT INTO epic_review_slowdowns (epic, revision, slowdowns) VALUES ($1, $2, $3)
ON CONFLICT (epic) DO UPDATE SET revision = excluded.revision, slowdowns = excluded.slowdowns;

-- name: GetEpicReviewSlowdowns :one
SELECT * FROM epic_review_slowdowns WHERE epic = $1;

-- name: FreezeEpicNodeRun :execrows
UPDATE epic_node_runs SET revision = $1
WHERE epic = $2 AND path = $3 AND attempt = $4 AND state = 'running' AND revision = '';

-- name: GetPaneSession :one
SELECT id FROM sessions WHERE kind = '' AND server = $1 AND pane = $2 AND host = $3 ORDER BY id LIMIT 1;

-- name: UpsertEpicSession :exec
INSERT INTO epic_sessions (epic, session, call, at, creator) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (epic, session) DO UPDATE SET call = excluded.call, at = excluded.at,
    creator = GREATEST(epic_sessions.creator, excluded.creator);

-- name: GetEpicSteerer :one
SELECT sessions.id, sessions.kind, sessions.server, sessions.pane, sessions.state FROM epics JOIN sessions ON sessions.id = epics.steerer WHERE epics.id = $1;

-- name: ListSteeredEpics :many
SELECT * FROM epics WHERE epics.steerer != '' AND epics.steerer = CAST(sqlc.arg(session) AS TEXT) ORDER BY epics.id;

-- name: ListEpicSessions :many
SELECT sessions.id AS session, sessions.kind, sessions.server, sessions.pane, sessions.label, sessions.dir,
       sessions.title, CAST(COALESCE((
           SELECT (orrery_internal.project_json(events.payload) #>> '{text}') FROM events
           WHERE events.session_id = sessions.id AND events.kind = 'engine_prompt'
           ORDER BY events.seq LIMIT 1
       ), '') AS TEXT) AS first_prompt,
       epic_sessions.call, epic_sessions.at, epic_sessions.creator
FROM epic_sessions
JOIN sessions ON sessions.id = epic_sessions.session
WHERE epic_sessions.epic = $1
ORDER BY epic_sessions.at DESC, epic_sessions.session;

-- name: GetSessionClaude :one
SELECT usage_key FROM session_usage_keys WHERE id = $1;

-- name: GetEpicSteererSession :one
SELECT epics.steerer AS session, CAST(COALESCE(session_usage_keys.usage_key, '') AS TEXT) AS usage_key
FROM epics LEFT JOIN session_usage_keys ON session_usage_keys.id = epics.steerer
WHERE epics.id = $1;

-- name: ListEpicStepSessions :many
SELECT steps.id AS session, CAST(COALESCE(session_usage_keys.usage_key, '') AS TEXT) AS usage_key
FROM steps LEFT JOIN session_usage_keys ON session_usage_keys.id = steps.id
WHERE steps.epic = $1
ORDER BY steps.id;

-- name: ListEpicCallerSessions :many
SELECT DISTINCT steps.caller AS session, CAST(COALESCE(session_usage_keys.usage_key, '') AS TEXT) AS usage_key
FROM steps LEFT JOIN session_usage_keys ON session_usage_keys.id = steps.caller
WHERE steps.epic = sqlc.arg(epic) AND steps.caller <> ''
  AND NOT EXISTS (SELECT 1 FROM steps AS own WHERE own.id = steps.caller AND own.epic = sqlc.arg(epic))
ORDER BY steps.caller;

-- name: ListStepEpicsOfClaudeSessions :many
SELECT DISTINCT session_usage_keys.usage_key, steps.epic
FROM steps JOIN session_usage_keys ON session_usage_keys.id = steps.id
WHERE session_usage_keys.usage_key = ANY(sqlc.arg(usage_keys)::text[])
ORDER BY session_usage_keys.usage_key, steps.epic;

-- name: ListSessionUsesOfClaudeSessions :many
SELECT session_usage_keys.usage_key, session_usage_keys.kind, CAST(COALESCE(steps.agent, '') AS TEXT) AS agent
FROM session_usage_keys LEFT JOIN steps ON steps.id = session_usage_keys.id
WHERE session_usage_keys.usage_key = ANY(sqlc.arg(usage_keys)::text[])
ORDER BY session_usage_keys.usage_key, session_usage_keys.id;

-- name: ListBilledAccountSeats :many
SELECT id, seat FROM llm_accounts WHERE kind = 'billed' AND seat <> '' ORDER BY id;

-- name: InsertCallerEvent :exec
INSERT INTO caller_events (event, session, at)
SELECT sqlc.arg(event), sqlc.arg(session), sqlc.arg(at)
WHERE NOT EXISTS (
    SELECT 1 FROM events AS prompts
    WHERE prompts.session_id = sqlc.arg(session) AND prompts.kind = 'engine_prompt'
      AND (orrery_internal.project_json(prompts.payload) #>> '{promptId}') = sqlc.arg(event)
      AND prompts.seq = (SELECT MAX(newest.seq) FROM events AS newest
                         WHERE newest.session_id = prompts.session_id AND newest.kind = 'engine_prompt'
                           AND (orrery_internal.project_json(newest.payload) #>> '{promptId}') = sqlc.arg(event))
      AND COALESCE((orrery_internal.project_json(prompts.payload) #>> '{sender}'), '') = 'event'
      AND EXISTS (
          SELECT 1 FROM prompt_states AS states
          WHERE states.session_id = prompts.session_id AND states.write_id = prompts.write_id
            AND states.state IN ('canceled', 'discarded')
            AND states.seq = (SELECT MAX(latest.seq) FROM prompt_states AS latest
                              WHERE latest.session_id = states.session_id AND latest.write_id = states.write_id)
      )
)
ON CONFLICT (event, session) DO NOTHING;

-- name: CountCallerEvent :one
SELECT COUNT(*) FROM caller_events WHERE event = $1 AND session = $2;

-- name: InsertPendingWork :exec
INSERT INTO pending_work (session, kind, work, event, started, ended)
VALUES (sqlc.arg(session), sqlc.arg(kind), sqlc.arg(work), sqlc.arg(event), sqlc.arg(started), 0);

-- name: EndPendingWork :exec
UPDATE pending_work SET ended = sqlc.arg(ended)
WHERE kind = sqlc.arg(kind) AND work = sqlc.arg(work) AND ended = 0;

-- name: ListOpenPendingWork :many
SELECT * FROM pending_work
WHERE pending_work.session = sqlc.arg(session) AND (pending_work.ended = 0 OR NOT EXISTS (
    SELECT 1 FROM caller_events
    WHERE caller_events.event = pending_work.event AND caller_events.session = pending_work.session
))
ORDER BY started, kind, work;

-- name: ListOwedPendingWork :many
SELECT sqlc.embed(pending_work), sessions.id AS caller_id, sessions.kind AS caller_kind,
       sessions.server AS caller_server, sessions.pane AS caller_pane, sessions.state AS caller_state
FROM pending_work
JOIN sessions ON sessions.id = pending_work.session
WHERE pending_work.ended <> 0 AND NOT EXISTS (
    SELECT 1 FROM caller_events
    WHERE caller_events.event = pending_work.event AND caller_events.session = pending_work.session
)
ORDER BY pending_work.ended, pending_work.kind, pending_work.work;

-- name: UpsertEpicSeen :exec
INSERT INTO epic_seen (epic, at) VALUES ($1, $2)
ON CONFLICT (epic) DO UPDATE SET at = excluded.at;

-- name: GetEpicSeen :one
SELECT at FROM epic_seen WHERE epic = $1;

-- name: ListEpicSeen :many
SELECT epic, at FROM epic_seen;

-- name: InsertPlannerAction :exec
INSERT INTO planner_actions (
    epic, turn, position, kind, node, task, close_kind, by_epic, reason, state, refusal, requirement, item,
    deliverable, files, remove_files, reviewer, split_tasks
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'pending', '', $10, $11, $12, $13, $14, $15, $16);

-- name: InsertPlannerActionWait :exec
INSERT INTO planner_action_waits (epic, turn, position, words, until, check_every, max_wait)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: ListPendingPlannerActions :many
SELECT * FROM planner_actions WHERE state = 'pending' ORDER BY epic, turn, position;

-- name: ListPendingPlannerActionWaits :many
SELECT planner_action_waits.* FROM planner_action_waits
JOIN planner_actions ON planner_actions.epic = planner_action_waits.epic
    AND planner_actions.turn = planner_action_waits.turn AND planner_actions.position = planner_action_waits.position
WHERE planner_actions.state = 'pending'
ORDER BY planner_action_waits.epic, planner_action_waits.turn, planner_action_waits.position;

-- name: CountPendingEpicPlannerActions :one
SELECT CAST(COUNT(*) AS BIGINT) FROM planner_actions WHERE state = 'pending' AND epic = $1;

-- name: SetPlannerActionState :execrows
UPDATE planner_actions SET state = sqlc.arg(state), refusal = sqlc.arg(refusal), park = sqlc.arg(park)
WHERE epic = sqlc.arg(epic) AND turn = sqlc.arg(turn) AND position = sqlc.arg(position) AND state = 'pending';

-- name: MaxTurnActionPark :one
SELECT CAST(COALESCE(MAX(park), 0) AS BIGINT) FROM planner_actions WHERE epic = $1 AND turn = $2;

-- name: InsertEpicPark :exec
INSERT INTO epic_parks (epic, seq, class, subject, chain, reason, created, state, stored_base, candidate)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: SetEpicParkState :exec
UPDATE epic_parks SET state = sqlc.arg(state) WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- ListEpicParksBefore lists the park rows of an epic stored before the park seq, the latest first.
-- name: ListEpicParksBefore :many
SELECT * FROM epic_parks WHERE epic = sqlc.arg(epic) AND seq < sqlc.arg(seq) ORDER BY seq DESC;

-- LatestEpicPass returns the latest time, in unix seconds, a node run of an epic ended passed or a release step of it
-- passed, or 0 when none has.
-- name: LatestEpicPass :one
SELECT CAST(GREATEST(
    COALESCE((SELECT MAX(runs.ended) FROM epic_node_runs AS runs
              WHERE runs.epic = sqlc.arg(epic) AND runs.outcome = 'passed'), 0),
    COALESCE((SELECT MAX(steps.at) FROM epic_release_runs AS steps
              WHERE steps.epic = sqlc.arg(epic) AND steps.part = 'release' AND steps.passed), 0)
) AS BIGINT);

-- name: ListEpicNodeRunsPassedAfter :many
SELECT path FROM epic_node_runs
WHERE epic = sqlc.arg(epic) AND outcome = 'passed' AND ended > sqlc.arg(after)
ORDER BY ended, path;

-- name: ListEpicReleaseStepsPassedAfter :many
SELECT position, attempt FROM epic_release_runs
WHERE epic = sqlc.arg(epic) AND part = 'release' AND passed AND at > sqlc.arg(after)
ORDER BY at, attempt, position;

-- name: MaxEpicParkSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) FROM epic_parks WHERE epic = $1;

-- name: GetLatestEpicPark :one
SELECT * FROM epic_parks WHERE epic = $1 ORDER BY seq DESC LIMIT 1;

-- name: GetLatestEpicParkOf :one
SELECT * FROM epic_parks WHERE epic = sqlc.arg(epic) AND class = sqlc.arg(class) AND subject = sqlc.arg(subject)
ORDER BY seq DESC LIMIT 1;

-- name: ListEpicChainParks :many
SELECT * FROM epic_parks WHERE epic = sqlc.arg(epic) AND chain = sqlc.arg(chain) ORDER BY seq;

-- name: ListEpicChainActions :many
SELECT planner_actions.* FROM planner_actions
JOIN epic_parks ON epic_parks.epic = planner_actions.epic AND epic_parks.seq = planner_actions.park
WHERE planner_actions.epic = sqlc.arg(epic) AND epic_parks.chain = sqlc.arg(chain)
  AND planner_actions.state IN ('taken', 'refused')
ORDER BY planner_actions.turn, planner_actions.position;

-- ReplacedEpicTask returns the lowest seq of a task the task named by subject replaces, or 0. Task F is replaced by the
-- task N named by subject when the planner failed F by a taken fail_task action, N was planned in the turn that consumed
-- the trigger T<F>-failed, N shares a claimed or contributed Requirement with F, and F was planned before N, so the
-- replacement chain runs back in seq order.
-- name: ReplacedEpicTask :one
SELECT CAST(COALESCE(MIN(failed.seq), 0) AS BIGINT)
FROM epic_tasks AS failed
JOIN epic_tasks AS planned ON planned.epic = failed.epic AND failed.seq < planned.seq
WHERE planned.epic = sqlc.arg(epic) AND 'T' || planned.seq = CAST(sqlc.arg(subject) AS TEXT)
  AND EXISTS (
      SELECT 1 FROM planner_actions AS action
      WHERE action.epic = failed.epic AND action.kind = 'fail_task' AND action.task = failed.seq
        AND action.state = 'taken'
  )
  AND EXISTS (
      SELECT 1 FROM epic_triggers AS trigger
      WHERE trigger.epic = failed.epic AND trigger.id = 'T' || failed.seq || '-failed'
        AND trigger.turn = planned.turn
  )
  AND EXISTS (
      SELECT 1 FROM (
          SELECT epic, task, requirement FROM epic_task_requirements
          UNION ALL
          SELECT epic, task, requirement FROM epic_task_contributes
      ) AS claimed
      JOIN (
          SELECT epic, task, requirement FROM epic_task_requirements
          UNION ALL
          SELECT epic, task, requirement FROM epic_task_contributes
      ) AS shared ON shared.epic = claimed.epic AND shared.requirement = claimed.requirement
      WHERE claimed.epic = failed.epic AND claimed.task = failed.seq
        AND shared.epic = planned.epic AND shared.task = planned.seq
  );

-- name: GetEpicTask :one
SELECT * FROM epic_tasks WHERE epic = $1 AND seq = $2;

-- name: ListOpenEpicSteps :many
SELECT id FROM steps WHERE epic = $1 AND end_value = '' ORDER BY started, id;

-- name: ListOpenEpicTaskSteps :many
SELECT id FROM steps WHERE epic = $1 AND task = $2 AND end_value = '' ORDER BY started, id;

-- name: UpsertArchivedRow :exec
INSERT INTO archived_rows (kind, id, archived_at, unarchived_at) VALUES ($1, $2, $3, 0)
ON CONFLICT (kind, id) DO UPDATE SET archived_at = excluded.archived_at, unarchived_at = 0;

-- name: UpsertUnarchivedRow :exec
INSERT INTO archived_rows (kind, id, archived_at, unarchived_at) VALUES ($1, $2, 0, $3)
ON CONFLICT (kind, id) DO UPDATE SET archived_at = 0, unarchived_at = excluded.unarchived_at;

-- name: ListArchivedRows :many
SELECT * FROM archived_rows ORDER BY kind, id;

-- name: UpsertPutOffQuestion :exec
INSERT INTO put_off_questions (kind, host, session_id, question, put_off_at) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT(kind, host, session_id, question) DO UPDATE SET put_off_at = excluded.put_off_at;

-- name: DeletePutOffQuestion :exec
DELETE FROM put_off_questions WHERE kind = $1 AND host = $2 AND session_id = $3 AND question = $4;

-- name: ListPutOffQuestions :many
SELECT * FROM put_off_questions ORDER BY kind, host, session_id, question;

-- name: DeleteUnhostedPaneDuplicatePutOffs :exec
DELETE FROM put_off_questions WHERE kind = 'pane' AND host = ''
    AND EXISTS (SELECT 1 FROM put_off_questions AS named WHERE named.kind = 'pane' AND named.host = sqlc.arg(host)
        AND named.session_id = put_off_questions.session_id AND named.question = put_off_questions.question);

-- name: NameUnhostedPanePutOffs :execrows
UPDATE put_off_questions SET host = sqlc.arg(host) WHERE kind = 'pane' AND host = '';

-- name: InsertPaneSend :exec
INSERT INTO pane_sends (host, pane, text, client, at) VALUES ($1, $2, $3, $4, $5);

-- name: InsertMessagePaneSend :exec
INSERT INTO pane_sends (host, pane, text, client, at, message) VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListPaneSends :many
SELECT * FROM pane_sends WHERE host = sqlc.arg(host) AND pane = sqlc.arg(pane)
    AND at >= sqlc.arg(from_at) AND at <= sqlc.arg(to_at)
ORDER BY at, id;

-- name: NameUnhostedPaneSends :execrows
UPDATE pane_sends SET host = sqlc.arg(host) WHERE host = '';

-- name: RenamePaneSendHosts :execrows
UPDATE pane_sends SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: UpsertClosureVerdict :exec
INSERT INTO closure_verdicts (session_id, changed, closed, why, at) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT(session_id) DO UPDATE SET changed = excluded.changed, closed = excluded.closed, why = excluded.why, at = excluded.at;

-- name: ListClosureVerdicts :many
SELECT * FROM closure_verdicts ORDER BY session_id;

-- name: GetClosureEngineSession :one
SELECT state, changed FROM sessions WHERE id = $1 AND kind = 'engine';

-- name: ListEpicIntegrateRunPaths :many
SELECT path FROM epic_node_runs WHERE epic = $1 AND node = $2 AND kind = 'integrate' ORDER BY source_ordinal;

-- name: InsertEpicAmendment :exec
INSERT INTO epic_amendments (
    epic, seq, requirement, amender, turn, position, prior_item, item, reason, base, state, red_run, created
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'checking', $11, $12);

-- name: MaxEpicAmendmentSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) FROM epic_amendments WHERE epic = $1;

-- name: ListEpicAmendments :many
SELECT * FROM epic_amendments WHERE epic = $1 ORDER BY seq;

-- name: ListOpenEpicAmendments :many
SELECT * FROM epic_amendments WHERE state IN ('checking', 'capturing') ORDER BY epic, seq;

-- name: GetEpicAmendment :one
SELECT * FROM epic_amendments WHERE epic = $1 AND seq = $2;

-- name: GetActionAmendment :one
SELECT * FROM epic_amendments WHERE epic = $1 AND amender = 'planner' AND turn = $2 AND position = $3;

-- name: CountOpenRequirementAmendments :one
SELECT COUNT(*) FROM epic_amendments
WHERE epic = $1 AND requirement = $2 AND state IN ('checking', 'capturing');

-- name: RetryEpicAmendmentRed :execrows
UPDATE epic_amendments SET red_attempt = sqlc.arg(red_attempt), red_run = sqlc.arg(red_run)
WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq) AND state = 'checking';

-- name: RetryEpicAmendmentGreen :execrows
UPDATE epic_amendments
SET green_attempt = sqlc.arg(green_attempt), green_run = sqlc.arg(green_run), repro_check = sqlc.arg(repro_check)
WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq) AND state = 'capturing';

-- name: RefuseEpicAmendment :execrows
UPDATE epic_amendments SET state = 'refused', refusal = sqlc.arg(refusal), settled = sqlc.arg(settled)
WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq) AND state = 'checking';

-- name: CaptureEpicAmendment :execrows
UPDATE epic_amendments
SET state = 'capturing', stored_base = sqlc.arg(stored_base), green_run = sqlc.arg(green_run),
    repro_check = sqlc.arg(repro_check), settled = sqlc.arg(settled)
WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq) AND state = 'checking';

-- name: ApplyEpicAmendment :execrows
UPDATE epic_amendments SET state = 'applied', settled = CASE WHEN settled = 0 THEN sqlc.arg(settled) ELSE settled END
WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq) AND state IN ('checking', 'capturing');

-- CountWorkingEvidenceNodeRuns counts the running node runs of an epic that capture its Requirements under ids of their
-- own: an evidence, integrate or sync run with a revision. A release run captures nothing.
-- name: CountWorkingEvidenceNodeRuns :one
SELECT COUNT(*) FROM epic_node_runs AS run
WHERE run.epic = sqlc.arg(epic) AND run.state = 'running'
  AND run.kind IN ('evidence', 'integrate') AND run.revision != '';

-- name: CountPendingAmendActions :one
SELECT COUNT(*) FROM planner_actions WHERE epic = $1 AND kind = 'amend_evidence' AND state = 'pending';

-- name: GetPlannerActionPark :one
SELECT park FROM planner_actions WHERE epic = $1 AND turn = $2 AND position = $3;

-- name: LinkPlannerActionPark :exec
UPDATE planner_actions SET park = sqlc.arg(park)
WHERE epic = sqlc.arg(epic) AND turn = sqlc.arg(turn) AND position = sqlc.arg(position) AND state = 'pending';

-- name: InsertCronJob :execrows
INSERT INTO cron_jobs (job_id, session, tool_use_id, cron, prompt, recurring, created_at, last_fire_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (session, tool_use_id) DO NOTHING;

-- name: GetCronJobByToolUse :one
SELECT * FROM cron_jobs WHERE session = $1 AND tool_use_id = $2;

-- name: DeleteCronJob :execrows
DELETE FROM cron_jobs WHERE session = $1 AND job_id = $2;

-- name: ListSessionCronJobs :many
SELECT * FROM cron_jobs WHERE session = $1 ORDER BY created_at, source_ordinal;

-- name: ListCronJobs :many
SELECT * FROM cron_jobs ORDER BY created_at, source_ordinal;

-- name: SetCronJobFired :exec
UPDATE cron_jobs SET last_fire_at = $1 WHERE job_id = $2;

-- name: DeleteSessionCronJobs :execrows
DELETE FROM cron_jobs WHERE session = $1;

-- name: InsertPromptState :execrows
INSERT INTO prompt_states (session_id, write_id, state)
SELECT sqlc.arg(session_id), sqlc.arg(write_id), sqlc.arg(state)
WHERE NOT EXISTS (
    SELECT 1 FROM prompt_states AS states
    WHERE states.session_id = sqlc.arg(session_id) AND states.write_id = sqlc.arg(write_id)
      AND states.state = 'started')
   OR ('canceled' <> sqlc.arg(state) AND 'discarded' <> sqlc.arg(state));

-- name: RemoveCarriedPrompt :execrows
UPDATE sessions
SET carried = (
    SELECT coalesce(json_agg(value)::text,'[]') FROM (
        SELECT value FROM json_array_elements_text(sessions.carried::json) WITH ORDINALITY AS entry(value,key) WHERE value <> CAST(sqlc.arg(write_id) AS TEXT) ORDER BY key
    )
)
WHERE id = sqlc.arg(id) AND EXISTS (
    SELECT 1 FROM json_array_elements_text(sessions.carried::json) WITH ORDINALITY AS entry(value,key) WHERE value = CAST(sqlc.arg(write_id) AS TEXT)
);

-- name: StartQueuedPrompt :exec
INSERT INTO prompt_states (session_id, write_id, state)
SELECT session_id, write_id, 'started' FROM prompt_states
WHERE seq = (SELECT MAX(newest.seq) FROM prompt_states AS newest
             WHERE newest.session_id = sqlc.arg(session_id) AND newest.write_id = sqlc.arg(write_id))
  AND state = 'queued';

-- name: DiscardUnstartedPrompts :exec
INSERT INTO prompt_states (session_id, write_id, state)
SELECT prompts.session_id, prompts.write_id, 'discarded' FROM events AS prompts
WHERE prompts.session_id = sqlc.arg(id) AND prompts.kind = 'engine_prompt' AND prompts.write_id <> ''
  AND prompts.seq > (SELECT sessions.prompts_from FROM sessions WHERE sessions.id = sqlc.arg(id))
  AND NOT EXISTS (
      SELECT 1 FROM prompt_states AS states
      WHERE states.session_id = prompts.session_id AND states.write_id = prompts.write_id
        AND states.state <> 'queued'
  );

-- name: DiscardUnstartedUnlessOwned :exec
INSERT INTO prompt_states (session_id, write_id, state)
SELECT prompts.session_id, prompts.write_id, 'discarded' FROM events AS prompts
WHERE prompts.session_id = sqlc.arg(id) AND prompts.kind = 'engine_prompt' AND prompts.write_id <> ''
  AND prompts.seq > (SELECT sessions.prompts_from FROM sessions WHERE sessions.id = sqlc.arg(id))
  AND (COALESCE((orrery_internal.project_json(prompts.payload) #>> '{sender}'), '') <> 'owner'
       OR (SELECT sessions.kind FROM sessions WHERE sessions.id = sqlc.arg(id)) = 'step')
  AND NOT EXISTS (
      SELECT 1 FROM prompt_states AS states
      WHERE states.session_id = prompts.session_id AND states.write_id = prompts.write_id
        AND states.state <> 'queued'
  );

-- name: CountOwnerPromptsOfWrite :one
SELECT COUNT(*) FROM events
WHERE session_id = sqlc.arg(session_id) AND kind = 'engine_prompt' AND write_id = sqlc.arg(write_id)
  AND COALESCE((orrery_internal.project_json(payload) #>> '{sender}'), '') = 'owner';

-- name: RecordDiscardedPrompt :exec
INSERT INTO prompt_states (session_id, write_id, state) VALUES (sqlc.arg(session_id), sqlc.arg(write_id), 'discarded');

-- name: ListPromptStates :many
SELECT CAST(COALESCE((orrery_internal.project_json(prompts.payload) #>> '{promptId}'), '') AS TEXT) AS prompt_id,
       CAST((orrery_internal.project_json(prompts.payload) #>> '{text}') AS TEXT) AS text,
       CAST(COALESCE((orrery_internal.project_json(prompts.payload) #>> '{sender}'), '') AS TEXT) AS sender,
       states.state
FROM prompt_states AS states
JOIN events AS prompts ON prompts.session_id = states.session_id AND prompts.kind = 'engine_prompt'
  AND prompts.write_id = states.write_id
WHERE states.session_id = sqlc.arg(id)
  AND states.seq IN (SELECT MAX(newest.seq) FROM prompt_states AS newest
                     WHERE newest.session_id = sqlc.arg(id) GROUP BY newest.write_id)
ORDER BY prompts.seq;

-- name: GetPromptWrite :one
SELECT events.write_id, CAST((orrery_internal.project_json(events.payload) #>> '{text}') AS TEXT) AS text,
       CAST(COALESCE((orrery_internal.project_json(events.payload) #>> '{sender}'), '') AS TEXT) AS sender
FROM events
WHERE events.session_id = sqlc.arg(session_id) AND events.kind = 'engine_prompt'
  AND (orrery_internal.project_json(events.payload) #>> '{promptId}') = sqlc.arg(prompt_id)
ORDER BY events.seq
LIMIT 1;

-- name: ListPromptsOfWrites :many
SELECT events.write_id, CAST(COALESCE((orrery_internal.project_json(events.payload) #>> '{promptId}'), '') AS TEXT) AS prompt_id,
       CAST((orrery_internal.project_json(events.payload) #>> '{text}') AS TEXT) AS text,
       CAST(COALESCE((orrery_internal.project_json(events.payload) #>> '{sender}'), '') AS TEXT) AS sender
FROM events
WHERE events.session_id = sqlc.arg(id) AND events.kind = 'engine_prompt'
  AND events.write_id IN (SELECT value FROM json_array_elements_text(sqlc.arg(write_ids)::text::json) AS item(value))
ORDER BY events.seq;

-- name: UnmarkEventOfWrite :exec
DELETE FROM caller_events
WHERE caller_events.session = sqlc.arg(session_id) AND caller_events.event IN (
    SELECT (orrery_internal.project_json(prompts.payload) #>> '{promptId}') FROM events AS prompts
    WHERE prompts.session_id = sqlc.arg(session_id) AND prompts.kind = 'engine_prompt'
      AND prompts.write_id <> '' AND prompts.write_id = sqlc.arg(write_id)
      AND COALESCE((orrery_internal.project_json(prompts.payload) #>> '{sender}'), '') = 'event'
      AND COALESCE((orrery_internal.project_json(prompts.payload) #>> '{promptId}'), '') <> ''
);

-- name: UnmarkUnstartedEvents :exec
DELETE FROM caller_events
WHERE caller_events.session = sqlc.arg(id) AND caller_events.event IN (
    SELECT (orrery_internal.project_json(prompts.payload) #>> '{promptId}') FROM events AS prompts
    WHERE prompts.session_id = sqlc.arg(id) AND prompts.kind = 'engine_prompt' AND prompts.write_id <> ''
      AND prompts.seq > (SELECT sessions.prompts_from FROM sessions WHERE sessions.id = sqlc.arg(id))
      AND COALESCE((orrery_internal.project_json(prompts.payload) #>> '{sender}'), '') = 'event'
      AND COALESCE((orrery_internal.project_json(prompts.payload) #>> '{promptId}'), '') <> ''
      AND NOT EXISTS (
          SELECT 1 FROM prompt_states AS states
          WHERE states.session_id = prompts.session_id AND states.write_id = prompts.write_id
            AND states.state <> 'queued'
      )
);

-- name: InsertPlannerUnresolvable :exec
INSERT INTO planner_unresolvable (epic, turn, position, gap, reason, recommended) VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListUnresolvableOfLastTurn :many
SELECT * FROM planner_unresolvable
WHERE planner_unresolvable.epic = sqlc.arg(epic)
  AND planner_unresolvable.turn = (
      SELECT MAX(epic_turns.seq) FROM epic_turns
      WHERE epic_turns.epic = sqlc.arg(epic) AND epic_turns.state = 'succeeded'
  )
ORDER BY planner_unresolvable.position;

-- name: ListEpicGapTurnsOf :many
SELECT * FROM epic_gap_turns WHERE epic = $1 AND gap = $2 ORDER BY turn;

-- name: InsertEpicGapTurn :exec
INSERT INTO epic_gap_turns (epic, gap, turn, reason, base, signature, created, tasks, runs, actions)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: ListEpicGapTurns :many
SELECT * FROM epic_gap_turns WHERE epic = $1 ORDER BY gap, turn;

-- name: ListEpicPlannerActions :many
SELECT * FROM planner_actions WHERE epic = $1 ORDER BY turn, position;

-- name: InsertEpicReviewRerun :exec
INSERT INTO epic_review_reruns (epic, reviewer, turn, position, created) VALUES ($1, $2, $3, $4, $5);

-- name: ListEpicReviewReruns :many
SELECT * FROM epic_review_reruns WHERE epic = $1 ORDER BY turn, position;

-- name: DeleteEpicReviewVerdictOf :execrows
DELETE FROM epic_review_verdicts WHERE epic = $1 AND reviewer = $2;

-- name: DeleteEpicClosuresOfReviewer :exec
DELETE FROM epic_closures WHERE epic_closures.epic = sqlc.arg(epic) AND epic_closures.finding IN (
    SELECT epic_ledger.id FROM epic_ledger
    WHERE epic_ledger.epic = sqlc.arg(epic) AND epic_ledger.reviewer = sqlc.arg(reviewer)
);

-- name: DeleteEpicLedgerOfReviewer :exec
DELETE FROM epic_ledger WHERE epic = $1 AND reviewer = $2;

-- name: SetEpicTaskNotes :exec
UPDATE epic_tasks SET notes = sqlc.arg(notes) WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: SetEpicTaskReviewReason :exec
UPDATE epic_task_reviews SET reason = sqlc.arg(reason)
WHERE epic_task_reviews.epic = sqlc.arg(epic) AND epic_task_reviews.task = sqlc.arg(task)
  AND epic_task_reviews.attempt = sqlc.arg(attempt) AND epic_task_reviews.position = sqlc.arg(position)
  AND epic_task_reviews.generation = (
      SELECT tasks.generation FROM epic_tasks AS tasks
      WHERE tasks.epic = epic_task_reviews.epic AND tasks.seq = epic_task_reviews.task
  );

-- name: ClearEpicTaskBatch :exec
UPDATE epic_tasks SET batch = '' WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: SetEpicTaskPark :exec
UPDATE epic_tasks SET park_class = sqlc.arg(park_class), park = sqlc.arg(park), park_wake = sqlc.arg(park_wake)
WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: ClearEpicTaskPark :exec
UPDATE epic_tasks SET park_class = '', park = '', park_wake = '' WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: NextEpicTaskGeneration :exec
UPDATE epic_tasks SET generation = generation + 1 WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: CountContract :one
SELECT CAST(COUNT(*) AS BIGINT) FROM contracts WHERE id = $1;

-- name: InsertContract :exec
INSERT INTO contracts (id, created, staged) VALUES ($1, $2, 1);

-- name: InsertContractVersion :exec
INSERT INTO contract_versions (contract, version, repository, title, care, body, decisions, open_decisions, words,
                               writer, at, changed_rows, changed_sections)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);

-- name: InsertContractState :exec
INSERT INTO contract_states (contract, seq, state, version, session, words, at, base, accepted_open)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: ListContractListings :many
SELECT contracts.id, contracts.created,
       newest.repository, newest.title, newest.care, newest.version, newest.open_decisions,
       CAST(COALESCE((
           SELECT opening.writer FROM contract_versions AS opening
           WHERE opening.contract = contracts.id AND opening.version = 1
       ), '') AS TEXT) AS conversation,
       CAST((
           SELECT newest_state.state FROM contract_states AS newest_state
           WHERE newest_state.contract = contracts.id ORDER BY newest_state.seq DESC LIMIT 1
       ) AS TEXT) AS state,
       CAST(GREATEST(newest.at, (
           SELECT newest_state.at FROM contract_states AS newest_state
           WHERE newest_state.contract = contracts.id ORDER BY newest_state.seq DESC LIMIT 1
       )) AS BIGINT) AS changed
FROM contracts
JOIN contract_versions AS newest ON newest.contract = contracts.id
WHERE newest.version = (
    SELECT MAX(versions.version) FROM contract_versions AS versions WHERE versions.contract = contracts.id
)
ORDER BY contracts.created, contracts.id;

-- name: GetContractListing :one
SELECT contracts.id, contracts.created,
       newest.repository, newest.title, newest.care, newest.version, newest.open_decisions,
       CAST(COALESCE((
           SELECT opening.writer FROM contract_versions AS opening
           WHERE opening.contract = contracts.id AND opening.version = 1
       ), '') AS TEXT) AS conversation,
       CAST((
           SELECT newest_state.state FROM contract_states AS newest_state
           WHERE newest_state.contract = contracts.id ORDER BY newest_state.seq DESC LIMIT 1
       ) AS TEXT) AS state,
       CAST(GREATEST(newest.at, (
           SELECT newest_state.at FROM contract_states AS newest_state
           WHERE newest_state.contract = contracts.id ORDER BY newest_state.seq DESC LIMIT 1
       )) AS BIGINT) AS changed
FROM contracts
JOIN contract_versions AS newest ON newest.contract = contracts.id
WHERE contracts.id = $1 AND newest.version = (
    SELECT MAX(versions.version) FROM contract_versions AS versions WHERE versions.contract = contracts.id
);

-- name: ListContractVersions :many
SELECT * FROM contract_versions WHERE contract = $1 ORDER BY version;

-- name: ListContractStates :many
SELECT * FROM contract_states WHERE contract = $1 ORDER BY seq;

-- name: CountContractStates :one
SELECT CAST(COUNT(*) AS BIGINT) FROM contract_states WHERE contract = $1;

-- name: GetContractVersion :one
SELECT * FROM contract_versions WHERE contract = $1 AND version = $2;

-- name: ListContractChangeEvents :many
SELECT states.contract, states.seq, states.state, states.version, states.session, states.words,
       entered.title, opening.writer AS conversation
FROM contract_states AS states
JOIN contract_versions AS entered ON entered.contract = states.contract AND entered.version = states.version
JOIN contract_versions AS opening ON opening.contract = states.contract AND opening.version = 1
WHERE states.session <> opening.writer
ORDER BY states.at, states.contract, states.seq;

-- name: CountDesign :one
SELECT CAST(COUNT(*) AS BIGINT) FROM designs WHERE id = $1;

-- name: InsertDesign :exec
INSERT INTO designs (id, title, conversation, created, host, idea, idea_messages, idea_writer, idea_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: UpdateDesignIdea :exec
UPDATE designs SET idea = $1, idea_messages = $2, idea_writer = $3, idea_at = $4 WHERE id = $5;

-- name: NameUnhostedDesigns :execrows
UPDATE designs SET host = sqlc.arg(host) WHERE host = '';

-- name: GetDesign :one
SELECT * FROM designs WHERE id = $1;

-- name: ListDesigns :many
SELECT * FROM designs ORDER BY created, id;

-- name: MaxDesignPosition :one
SELECT CAST(COALESCE(MAX(position), 0) AS BIGINT) FROM design_contracts WHERE design = $1;

-- name: InsertDesignContract :exec
INSERT INTO design_contracts (contract, design, position, added) VALUES ($1, $2, $3, $4);

-- name: GetContractDesign :one
SELECT design FROM design_contracts WHERE contract = $1;

-- name: ListDesignContracts :many
SELECT members.contract, members.position, newest.repository, newest.title,
       CAST((
           SELECT newest_state.state FROM contract_states AS newest_state
           WHERE newest_state.contract = members.contract ORDER BY newest_state.seq DESC LIMIT 1
       ) AS TEXT) AS state,
       CAST(COALESCE(epics.id, '') AS TEXT) AS epic,
       CAST(COALESCE(epics.phase, '') AS TEXT) AS epic_phase
FROM design_contracts AS members
JOIN contract_versions AS newest ON newest.contract = members.contract
LEFT JOIN epics ON epics.id = members.contract
WHERE members.design = $1 AND newest.version = (
    SELECT MAX(versions.version) FROM contract_versions AS versions WHERE versions.contract = members.contract
)
ORDER BY members.position;

-- name: ListDesignEdges :many
SELECT * FROM design_edges WHERE design = $1 ORDER BY created, contract, after;

-- name: InsertDesignEdge :exec
INSERT INTO design_edges (design, contract, after, created, reason) VALUES ($1, $2, $3, $4, $5);

-- name: SetDesignEdgeReason :exec
UPDATE design_edges SET reason = sqlc.arg(reason) WHERE contract = sqlc.arg(contract) AND after = sqlc.arg(after);

-- name: DeleteDesignEdge :execrows
DELETE FROM design_edges
WHERE design = sqlc.arg(design) AND contract = sqlc.arg(contract) AND after = sqlc.arg(after);

-- name: DeleteEdgesOutsideDesign :exec
-- Deletes every edge that names member on either side and belongs to a design other than design.
DELETE FROM design_edges
WHERE (contract = sqlc.arg(member) OR after = sqlc.arg(member)) AND design <> sqlc.arg(design);

-- name: ListContractPredecessors :many
SELECT CAST(COALESCE(epics.phase, '') AS TEXT) AS epic_phase
FROM design_edges AS edges
LEFT JOIN epics ON epics.id = edges.after
WHERE edges.contract = $1
ORDER BY edges.after;

-- name: ListPredecessorStates :many
-- A predecessor that is still a draft has no contract_states row: it reads as state 'draft' since the draft's created.
SELECT edges.after AS contract,
       CAST(COALESCE((
           SELECT newest.state FROM contract_states AS newest
           WHERE newest.contract = edges.after ORDER BY newest.seq DESC LIMIT 1
       ), (SELECT 'draft' FROM contract_drafts AS drafts WHERE drafts.id = edges.after), '') AS TEXT) AS state,
       CAST(COALESCE((
           SELECT newest.at FROM contract_states AS newest
           WHERE newest.contract = edges.after ORDER BY newest.seq DESC LIMIT 1
       ), (SELECT drafts.created FROM contract_drafts AS drafts WHERE drafts.id = edges.after), 0) AS BIGINT) AS state_at,
       CAST(COALESCE(after_epics.phase, '') AS TEXT) AS epic_phase,
       CAST(COALESCE(after_epics.phase_at, 0) AS BIGINT) AS phase_at
FROM design_edges AS edges
LEFT JOIN epics AS after_epics ON after_epics.id = edges.after
WHERE edges.contract = $1
ORDER BY edges.after;

-- name: ListHeldEpics :many
SELECT epics.id, epics.repository, epics.host,
       CAST(COALESCE(held.seq, 0) AS BIGINT) AS question,
       CAST(COALESCE(held.text, '') AS TEXT) AS question_text,
       CAST(COALESCE(held.state, '') AS TEXT) AS question_state,
       CAST(COALESCE(held.choice, '') AS TEXT) AS answer
FROM epics
LEFT JOIN epic_questions AS held ON held.epic = epics.id AND held.seq = (
    SELECT MAX(newest.seq) FROM epic_questions AS newest WHERE newest.epic = epics.id AND newest.label = 'held'
)
WHERE epics.phase = 'held' ORDER BY epics.created, epics.id;

-- name: StartHeldEpic :execrows
UPDATE epics SET base = sqlc.arg(base), stored_base = sqlc.arg(base), phase = 'accepted', phase_at = sqlc.arg(at)
WHERE id = sqlc.arg(id) AND phase = 'held';

-- name: GetLoneContract :one
SELECT contracts.id, contracts.created,
       newest.repository, newest.title,
       CAST(COALESCE((
           SELECT opening.writer FROM contract_versions AS opening
           WHERE opening.contract = contracts.id AND opening.version = 1
       ), '') AS TEXT) AS conversation,
       CAST((
           SELECT newest_state.state FROM contract_states AS newest_state
           WHERE newest_state.contract = contracts.id ORDER BY newest_state.seq DESC LIMIT 1
       ) AS TEXT) AS state,
       CAST(COALESCE(epics.id, '') AS TEXT) AS epic,
       CAST(COALESCE(epics.phase, '') AS TEXT) AS epic_phase
FROM contracts
JOIN contract_versions AS newest ON newest.contract = contracts.id
LEFT JOIN epics ON epics.id = contracts.id
WHERE contracts.id = $1 AND NOT EXISTS (
    SELECT 1 FROM design_contracts AS members WHERE members.contract = contracts.id
) AND newest.version = (
    SELECT MAX(versions.version) FROM contract_versions AS versions WHERE versions.contract = contracts.id
);

-- name: ListLoneContracts :many
SELECT contracts.id, contracts.created,
       newest.repository, newest.title,
       CAST(COALESCE((
           SELECT opening.writer FROM contract_versions AS opening
           WHERE opening.contract = contracts.id AND opening.version = 1
       ), '') AS TEXT) AS conversation,
       CAST((
           SELECT newest_state.state FROM contract_states AS newest_state
           WHERE newest_state.contract = contracts.id ORDER BY newest_state.seq DESC LIMIT 1
       ) AS TEXT) AS state,
       CAST(COALESCE(epics.id, '') AS TEXT) AS epic,
       CAST(COALESCE(epics.phase, '') AS TEXT) AS epic_phase
FROM contracts
JOIN contract_versions AS newest ON newest.contract = contracts.id
LEFT JOIN epics ON epics.id = contracts.id
WHERE NOT EXISTS (
    SELECT 1 FROM design_contracts AS members WHERE members.contract = contracts.id
) AND newest.version = (
    SELECT MAX(versions.version) FROM contract_versions AS versions WHERE versions.contract = contracts.id
)
ORDER BY contracts.created, contracts.id;

-- name: InsertIntegrateRound :exec
INSERT INTO integrate_rounds (
    epic, path, attempt, task, round, step, verdict, head, explanation, outcome, failure, signature, created
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (epic, path, attempt, task, round) DO NOTHING;

-- name: ComposeIntegrateRound :execrows
UPDATE integrate_rounds SET outcome = 'composed'
WHERE integrate_rounds.epic = sqlc.arg(epic) AND integrate_rounds.path = sqlc.arg(path)
  AND integrate_rounds.attempt = sqlc.arg(attempt) AND integrate_rounds.task = sqlc.arg(task)
  AND integrate_rounds.round = sqlc.arg(round) AND integrate_rounds.outcome = ''
  AND EXISTS (
      SELECT 1 FROM epic_node_runs AS runs
      WHERE runs.epic = integrate_rounds.epic AND runs.path = integrate_rounds.path
        AND runs.attempt = integrate_rounds.attempt AND runs.state = 'running'
  );

-- name: SetIntegrateRunWork :exec
UPDATE epic_node_runs SET revision = sqlc.arg(revision), result = sqlc.arg(result)
WHERE epic = sqlc.arg(epic) AND path = sqlc.arg(path) AND attempt = sqlc.arg(attempt) AND state = 'running';

-- name: SwapIntegrateRunResult :execrows
UPDATE epic_node_runs SET result = sqlc.arg(result)
WHERE epic = sqlc.arg(epic) AND path = sqlc.arg(path) AND attempt = sqlc.arg(attempt) AND state = 'running'
  AND result = sqlc.arg(was);

-- name: FailIntegrateRound :execrows
UPDATE integrate_rounds SET outcome = 'failed', failure = sqlc.arg(failure), signature = sqlc.arg(signature)
WHERE epic = sqlc.arg(epic) AND path = sqlc.arg(path) AND attempt = sqlc.arg(attempt)
  AND task = sqlc.arg(task) AND round = sqlc.arg(round) AND outcome = '';

-- name: ListEpicIntegrateRounds :many
SELECT * FROM integrate_rounds WHERE epic = $1 ORDER BY path, attempt, task, round;

-- name: InsertReproRuling :exec
INSERT INTO repro_rulings (epic, repro_check, judge, step, verdict, reason, created, step_end)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (epic, repro_check, judge) DO NOTHING;

-- name: ListEpicReproRulings :many
SELECT * FROM repro_rulings WHERE epic = $1 ORDER BY repro_check, judge;

-- name: InsertGateTriage :exec
INSERT INTO gate_triages (epic, check_id, path, step, verdict, evidence, citation, reason, created)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (epic, check_id) DO NOTHING;

-- name: ListEpicGateTriages :many
SELECT * FROM gate_triages WHERE epic = $1 ORDER BY created, check_id;

-- name: InsertLLMAccount :exec
INSERT INTO llm_accounts (id, name, provider, plan, token, fingerprint, created, kind, seat) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: GetLLMAccount :one
SELECT id, name, provider, plan, fingerprint, created, kind, seat, group_id FROM llm_accounts WHERE id = $1;

-- name: ListLLMAccounts :many
SELECT id, name, provider, plan, fingerprint, created, kind, seat, group_id FROM llm_accounts ORDER BY created, id;

-- name: UsageAccountRevision :one
SELECT revision FROM usage_account_revision WHERE id = 1;

-- name: ListUsageAccounts :many
SELECT id, name, provider, kind, seat FROM llm_accounts ORDER BY id;

-- name: CountLLMAccount :one
SELECT CAST(COUNT(*) AS BIGINT) FROM llm_accounts WHERE id = $1;

-- name: RenameLLMAccount :execrows
UPDATE llm_accounts SET name = $1 WHERE id = $2;

-- name: DeleteLLMAccount :exec
DELETE FROM llm_accounts WHERE id = $1;

-- name: SetLLMAccountGroup :execrows
UPDATE llm_accounts SET group_id = $1 WHERE id = $2;

-- name: ClearLLMAccountGroup :exec
UPDATE llm_accounts SET group_id = '' WHERE group_id = $1;

-- name: InsertAccountGroup :exec
INSERT INTO account_groups (id, name, colour, position) VALUES ($1, $2, $3, $4);

-- name: GetAccountGroup :one
SELECT id, name, colour FROM account_groups WHERE id = $1;

-- name: ListAccountGroups :many
SELECT id, name, colour FROM account_groups ORDER BY position, id;

-- name: NextAccountGroupPosition :one
SELECT CAST(COALESCE(MAX(position) + 1, 0) AS BIGINT) FROM account_groups;

-- name: RenameAccountGroup :exec
UPDATE account_groups SET name = $1 WHERE id = $2;

-- name: RecolourAccountGroup :exec
UPDATE account_groups SET colour = $1 WHERE id = $2;

-- name: SetAccountGroupPosition :exec
UPDATE account_groups SET position = $1 WHERE id = $2;

-- name: DeleteAccountGroup :exec
DELETE FROM account_groups WHERE id = $1;

-- name: GetAccountDefault :one
SELECT account FROM account_default WHERE id = 1;

-- name: UpsertAccountDefault :exec
INSERT INTO account_default (id, account) VALUES (1, $1)
ON CONFLICT (id) DO UPDATE SET account = excluded.account;

-- name: ListAccountPins :many
SELECT dir, account, created FROM account_pins ORDER BY dir;

-- name: GetAccountPin :one
SELECT dir, account, created FROM account_pins WHERE dir = $1;

-- name: GetAccountPinNaming :one
SELECT dir, account, created FROM account_pins WHERE account = $1 ORDER BY dir LIMIT 1;

-- name: UpsertAccountPin :exec
INSERT INTO account_pins (dir, account, created) VALUES ($1, $2, $3)
ON CONFLICT (dir) DO UPDATE SET account = excluded.account, created = excluded.created;

-- name: DeleteAccountPin :execrows
DELETE FROM account_pins WHERE dir = $1;

-- name: ListConversationDirs :many
SELECT dir FROM sessions WHERE host = $1 AND kind IN ('', 'engine') AND dir <> '' ORDER BY id;

-- name: ListHostStepWorkspaces :many
SELECT workspace FROM steps WHERE host = $1 AND workspace <> '' ORDER BY id;

-- name: DeleteRouteBindings :exec
DELETE FROM route_bindings;

-- name: DeleteRouteContexts :exec
DELETE FROM route_contexts;

-- name: DeleteRouteSeats :exec
DELETE FROM route_seats;

-- name: DeleteRouteRegistry :exec
DELETE FROM route_registry;

-- name: InsertRouteRegistry :exec
INSERT INTO route_registry (id, default_context) VALUES (1, $1);

-- name: GetRouteRegistry :one
SELECT * FROM route_registry WHERE id = 1;

-- name: InsertRouteSeat :exec
INSERT INTO route_seats (id, auth_mode, upstream, model, api_key_env_file, aws_profile, aws_region, model_map_env_file,
                         billing, speed, cache_ttl, insecure, strip_cache_control, strict_structured_output,
                         max_input_tokens, strip_betas)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16);

-- name: ListRouteSeats :many
SELECT * FROM route_seats ORDER BY id;

-- name: InsertRouteContext :exec
INSERT INTO route_contexts (id, default_seat, has_subagents, subagent_default_seat) VALUES ($1, $2, $3, $4);

-- name: ListRouteContexts :many
SELECT * FROM route_contexts ORDER BY id;

-- name: InsertRouteBinding :exec
INSERT INTO route_bindings (context, scope, selector, seat) VALUES ($1, $2, $3, $4);

-- name: ListRouteBindings :many
SELECT * FROM route_bindings ORDER BY context, scope, selector;

-- name: ListLLMAccountTokens :many
SELECT id, token FROM llm_accounts ORDER BY id;

-- name: GetContractStaged :one
SELECT staged FROM contracts WHERE id = $1;

-- name: UpsertContractDraft :exec
INSERT INTO contract_drafts (id, design, repository, title, body, decisions, words, writer, created, updated)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (id) DO UPDATE SET design = excluded.design, repository = excluded.repository, title = excluded.title,
    body = excluded.body, decisions = excluded.decisions, words = excluded.words, writer = excluded.writer,
    updated = excluded.updated;

-- name: GetContractDraft :one
SELECT * FROM contract_drafts WHERE id = $1;

-- name: ListDesignDrafts :many
SELECT * FROM contract_drafts WHERE design = $1 ORDER BY created, id;

-- name: DeleteContractDraft :exec
DELETE FROM contract_drafts WHERE id = $1;

-- name: InsertDesignStep :exec
INSERT INTO design_steps (step, design, kind, subject, repository, revision, delta, created)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: GetDesignStep :one
SELECT * FROM design_steps WHERE step = $1;

-- name: SetDesignStepDoing :exec
UPDATE design_steps SET doing = $1 WHERE step = $2;

-- name: ListDesignSteps :many
SELECT * FROM design_steps WHERE design = $1 ORDER BY created, step;

-- name: ListRunningDesignSteps :many
SELECT design_steps.* FROM design_steps
JOIN steps ON steps.id = design_steps.step
WHERE steps.end_value = '' AND CAST(COALESCE(
    (SELECT newest.session FROM design_conversations AS newest WHERE newest.design = design_steps.design
     ORDER BY newest.seq DESC LIMIT 1),
    (SELECT designs.conversation FROM designs WHERE designs.id = design_steps.design),
    (SELECT opening.writer FROM contract_versions AS opening
     WHERE opening.contract = design_steps.design AND opening.version = 1 AND NOT EXISTS (
         SELECT 1 FROM design_contracts AS members WHERE members.contract = opening.contract))
) AS TEXT) = CAST(sqlc.arg(session) AS TEXT)
ORDER BY design_steps.created, design_steps.step;

-- name: InsertDesignQuestion :exec
INSERT INTO design_questions (design, seq, contract, text, options, recommendation, asker, asked, choices, reason,
                              concerns, finding)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12);

-- name: NextDesignQuestionSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) + 1 AS BIGINT) FROM design_questions WHERE design = $1;

-- name: AnswerDesignQuestion :execrows
UPDATE design_questions SET answer = sqlc.arg(answer), accepted = sqlc.arg(accepted), maker = sqlc.arg(maker),
    quote = sqlc.arg(quote), maker_reason = sqlc.arg(maker_reason), delegation = sqlc.arg(delegation),
    answerer = sqlc.arg(answerer), answered = sqlc.arg(answered), place = sqlc.arg(place)
WHERE design = sqlc.arg(design) AND seq = sqlc.arg(seq) AND answered = 0;

-- name: CloseDesignQuestionByAccept :execrows
UPDATE design_questions SET answer = sqlc.arg(answer), closed_by = 'accept', maker = sqlc.arg(maker),
    quote = sqlc.arg(quote), maker_reason = sqlc.arg(maker_reason), delegation = sqlc.arg(delegation),
    answerer = sqlc.arg(answerer), answered = sqlc.arg(answered)
WHERE design = sqlc.arg(design) AND seq = sqlc.arg(seq) AND answered = 0;

-- name: GetDesignQuestion :one
SELECT * FROM design_questions WHERE design = $1 AND seq = $2;

-- name: ListDesignQuestions :many
SELECT * FROM design_questions WHERE design = $1 ORDER BY seq;

-- name: InsertDesignDisposition :exec
INSERT INTO design_dispositions (design, seq, item, disposition, reason, boundary, maker, quote, maker_reason,
                                 delegation, session, at, revised)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);

-- name: NextDesignDispositionSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) + 1 AS BIGINT) FROM design_dispositions WHERE design = $1;

-- name: ListDesignDispositions :many
SELECT * FROM design_dispositions WHERE design = $1 ORDER BY seq;

-- name: InsertDesignApproach :exec
INSERT INTO design_approaches (design, seq, name, shape, cost, wins, loses, reconsider, research, recommended, reason,
                               session, at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);

-- name: ListDesignApproaches :many
SELECT * FROM design_approaches WHERE design = $1 ORDER BY seq;

-- name: InsertDesignApproachChoice :exec
INSERT INTO design_approach_choices (design, seq, approach, words, maker, quote, maker_reason, delegation, session, at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: ListDesignApproachChoices :many
SELECT * FROM design_approach_choices WHERE design = $1 ORDER BY seq;

-- name: InsertDesignDelegation :exec
INSERT INTO design_delegations (design, seq, kinds, message, session, at) VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListDesignDelegations :many
SELECT * FROM design_delegations WHERE design = $1 ORDER BY seq;

-- name: InsertDesignConversation :exec
INSERT INTO design_conversations (design, seq, session, previous, at) VALUES ($1, $2, $3, $4, $5);

-- name: ListDesignConversations :many
SELECT * FROM design_conversations WHERE design = $1 ORDER BY seq;

-- name: NewestDesignConversation :one
SELECT * FROM design_conversations WHERE design = $1 ORDER BY seq DESC LIMIT 1;

-- name: ActiveReviewPlan :one
SELECT a.design,c.contract,c.revision
FROM delivery_changes c
JOIN delivery_attention d ON d.contract=c.contract
JOIN delivery_agreements a ON a.contract=c.contract
WHERE c.change_id=$1 AND d.state='active'
AND c.revision=(SELECT max(p.revision) FROM delivery_plans p WHERE p.contract=c.contract);

-- name: NextDesignLogSeq :one
SELECT CAST(COALESCE(max(seq), 0) + 1 AS BIGINT) FROM design_log WHERE design=$1;

-- name: InsertDesignLogLine :exec
INSERT INTO design_log (design, seq, at, maker, session, what, ids, words, place)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: ListDesignLog :many
SELECT * FROM design_log WHERE design = $1 ORDER BY seq;

-- name: ListOwedDesignLines :many
-- Match designLineOwed and DesignLineEvent. A standalone contract is a
-- Design of one whose opening writer is the initial conversation.
WITH initial AS (
    SELECT id, conversation FROM designs
    UNION ALL
    SELECT c.id, v.writer FROM contracts c
    JOIN contract_versions v ON v.contract=c.id AND v.version=1
    WHERE NOT EXISTS (SELECT 1 FROM design_contracts m WHERE m.contract=c.id)
)
SELECT sqlc.embed(design_log), s.id, s.kind, s.server, s.pane, s.state
FROM design_log JOIN initial g ON g.id=design_log.design
LEFT JOIN LATERAL (
    SELECT c.session FROM design_conversations c WHERE c.design=g.id ORDER BY c.seq DESC LIMIT 1
) latest ON true
JOIN sessions s ON s.id=COALESCE(latest.session, g.conversation)
WHERE ((design_log.maker='owner' AND design_log.session=''
    AND design_log.what NOT IN ('accepted', 'set aside', 'reopened'))
    OR (design_log.maker='orreryd' AND design_log.what='plan review' AND EXISTS (
        SELECT 1 FROM delivery_changes c
        JOIN delivery_attention a ON a.contract=c.contract
        JOIN epics e ON e.id=c.change_id
        WHERE c.contract=(design_log.ids::jsonb ->> 0)
          AND c.change_id=(design_log.ids::jsonb ->> 1)
          AND c.revision::text=(design_log.ids::jsonb ->> 2)
          AND c.revision=(SELECT max(p.revision) FROM delivery_plans p WHERE p.contract=c.contract)
          AND a.state='active' AND e.phase NOT IN ('done','released') AND e.phase NOT LIKE 'closed_%'
    )))
    AND NOT EXISTS (
        SELECT 1 FROM caller_events e
        WHERE e.event='design:' || design_log.design || ':' || design_log.seq
          AND (e.session=s.id OR (design_log.maker='orreryd' AND design_log.what='plan review'))
    );

-- name: InsertContractStepRead :exec
INSERT INTO design_step_reads (step, contract, version) VALUES ($1, $2, $3);

-- name: ListContractStepReads :many
SELECT * FROM design_step_reads WHERE contract = $1 ORDER BY step;

-- name: ListStepReadsOfStep :many
SELECT * FROM design_step_reads WHERE step = $1 ORDER BY contract;

-- name: GetContractWorking :one
SELECT * FROM contract_working WHERE contract = $1;

-- name: UpsertContractWorking :exec
INSERT INTO contract_working (contract, version, body, decisions, writer, created, updated)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (contract) DO UPDATE SET version = excluded.version, body = excluded.body,
    decisions = excluded.decisions, writer = excluded.writer, updated = excluded.updated;

-- name: DeleteContractWorking :exec
DELETE FROM contract_working WHERE contract = $1;

-- name: InsertContractRowWrite :exec
INSERT INTO contract_row_writes (contract, seq, version, row, action, depends, words, maker, quote, maker_reason,
                                 delegation, session, at, step, value, rated)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16);

-- name: ListContractRowWrites :many
SELECT * FROM contract_row_writes WHERE contract = $1 ORDER BY seq;

-- name: InsertContractRefusal :exec
INSERT INTO contract_refusals (contract, seq, version, field, text, session, at) VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: ListContractRefusals :many
SELECT * FROM contract_refusals WHERE contract = $1 ORDER BY seq;

-- name: InsertContractShown :exec
INSERT INTO contract_shown (contract, version, row, at) VALUES ($1, $2, $3, $4);

-- name: ListContractShown :many
SELECT * FROM contract_shown WHERE contract = $1 ORDER BY version, row;

-- name: SetContractStateMaker :exec
UPDATE contract_states SET maker = sqlc.arg(maker), quote = sqlc.arg(quote), maker_reason = sqlc.arg(maker_reason),
    delegation = sqlc.arg(delegation)
WHERE contract = sqlc.arg(contract) AND seq = sqlc.arg(seq);

-- name: GetStandingEpicWait :one
SELECT * FROM epic_waits WHERE epic = $1 AND state = 'standing';

-- name: ListStandingEpicWaits :many
SELECT * FROM epic_waits WHERE state = 'standing' ORDER BY epic;

-- name: MaxEpicWaitSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) FROM epic_waits WHERE epic = $1;

-- name: InsertEpicWait :exec
INSERT INTO epic_waits (epic, seq, words, until, decision, start, check_every, max_wait, next_check, deadline, state)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, 'standing');

-- name: EndStandingEpicWait :exec
UPDATE epic_waits SET state = 'ended', ended = sqlc.arg(ended), ended_by = sqlc.arg(ended_by)
WHERE epic = sqlc.arg(epic) AND state = 'standing';

-- name: SetEpicWaitWake :exec
UPDATE epic_waits SET seen = sqlc.arg(seen), wakes = sqlc.arg(wakes)
WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: CheckEpicWait :exec
UPDATE epic_waits SET checks = sqlc.arg(checks), next_check = sqlc.arg(next_check)
WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq) AND state = 'standing';

-- name: SetEpicWaitDeadlineQuestion :exec
UPDATE epic_waits SET deadline_question = sqlc.arg(question)
WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq) AND state = 'standing';

-- name: RestartEpicWait :exec
UPDATE epic_waits SET start = sqlc.arg(start), next_check = sqlc.arg(next_check), deadline = sqlc.arg(deadline),
    deadline_question = 0
WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq) AND state = 'standing';

-- name: SessionEventsOfKind :many
SELECT seq, session_id, kind, at, payload, write_id, answered FROM events
WHERE session_id = sqlc.arg(session) AND kind = sqlc.arg(kind)
ORDER BY seq DESC;

-- name: ListDesignNoticesTold :many
SELECT design, epic, contract, question, step FROM design_notices_told
ORDER BY design, epic, contract, question, step;

-- name: InsertDesignNoticeTold :exec
INSERT INTO design_notices_told (design, epic, contract, question, step, told) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (design, epic, contract, question, step) DO NOTHING;

-- name: InsertProcessRun :one
INSERT INTO process_runs (kind, repository, epic, task, step, gate, round, host, argv, command, command_key, workspace,
    revision, started, ended, run_usec, exit, killed, cpu_usec, peak_bytes, host_load_start, host_load_end, machine,
    machine_instance, machine_load_start, machine_load_end, output, queued_at, granted_at, work_usec, runner, gpu,
    peak_vram_bytes, "grant", longest_stall_usec, held_usec, stop_choice, stop_reason, no_output, key_lines, stdout, stderr)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32, $33, $34, $35, $36, $37, $38, $39, $40, $41, $42)
RETURNING id;

-- name: GetProcessRun :one
SELECT * FROM process_runs WHERE id = $1;

-- name: ListProcessRuns :many
SELECT * FROM process_runs WHERE $1 = '' OR repository = $1
ORDER BY COALESCE(ended, started) DESC NULLS LAST, id DESC;

-- name: InsertProcessRunTest :exec
INSERT INTO process_run_tests (run, name, package, duration_usec, outcome) VALUES ($1, $2, $3, $4, $5);

-- name: ListProcessRunTests :many
SELECT * FROM process_run_tests WHERE run = $1 ORDER BY duration_usec DESC, name;

-- name: GateHistory :many
SELECT * FROM process_runs
WHERE repository = sqlc.arg(repository) AND kind IN ('step gate', 'node check') AND exit = 0
    AND COALESCE(killed, 0) = 0 AND process_runs.epic <> sqlc.arg(epic) AND command_key = sqlc.arg(command_key)
    AND output NOT IN (SELECT 'node check ' || sample FROM epic_node_checks
                       WHERE epic_node_checks.epic=sqlc.arg(epic) AND sample<>'')
    AND CASE WHEN machine <> '' THEN machine ELSE host END = sqlc.arg(machine)
ORDER BY ended DESC NULLS LAST, id DESC
LIMIT sqlc.arg(max_runs)::bigint;

-- name: GetCheckRun :one
SELECT * FROM process_runs WHERE output = sqlc.arg(output)
ORDER BY COALESCE(ended, started) DESC NULLS LAST, id DESC
LIMIT 1;

-- name: MeasuredCommandSize :many
SELECT cpu_usec, peak_bytes, run_usec, work_usec, gpu, peak_vram_bytes, held_usec FROM process_runs
WHERE repository = sqlc.arg(repository) AND argv = sqlc.arg(argv) AND killed = 0
    AND kind IN ('capture', 'node check', 'step gate', 'command') AND cpu_usec IS NOT NULL AND peak_bytes IS NOT NULL
    AND held_usec IS NOT NULL
    AND (CAST(sqlc.arg(task) AS TEXT) = '' OR (epic = CAST(sqlc.arg(epic) AS TEXT) AND task = CAST(sqlc.arg(task) AS TEXT)))
    AND (machine = '' OR work_usec IS NOT NULL
        OR CASE WHEN strpos(machine, '/') = 0 THEN machine ELSE substr(machine, 1, strpos(machine, '/') - 1) END = host)
ORDER BY ended DESC NULLS LAST, id DESC
LIMIT sqlc.arg(max_runs)::bigint;

-- name: LatestTaskCommandMachine :one
SELECT machine, host, machine_instance FROM process_runs
WHERE repository = sqlc.arg(repository) AND argv = sqlc.arg(argv) AND epic = sqlc.arg(epic) AND task = sqlc.arg(task)
  AND runner = ''
ORDER BY ended DESC NULLS LAST, id DESC
LIMIT 1;

-- name: LatestCommandMachine :one
SELECT machine, host, machine_instance FROM process_runs WHERE repository = sqlc.arg(repository) AND argv = sqlc.arg(argv)
  AND runner = ''
ORDER BY ended DESC NULLS LAST, id DESC
LIMIT 1;

-- name: MeasuredDurations :many
WITH ranked AS (
    SELECT r.id, row_number() OVER (
        PARTITION BY r.kind, r.command_key ORDER BY r.ended DESC NULLS LAST, r.id DESC
    ) AS position
    FROM process_runs r
    WHERE r.repository = $1 AND r.killed = 0 AND r.run_usec > 0
      AND r.kind IN ('capture', 'node check', 'step gate', 'release step')
)
SELECT g.kind, g.argv, g.run_usec
FROM ranked JOIN process_runs g ON g.id = ranked.id
WHERE ranked.position = 1
ORDER BY g.ended DESC NULLS LAST, g.id DESC;

-- name: NewestPassingRunTimes :many
SELECT run_usec FROM process_runs
WHERE repository = sqlc.arg(repository) AND kind = sqlc.arg(kind) AND command_key = sqlc.arg(command_key)
    AND machine = sqlc.arg(machine) AND exit = 0 AND killed = 0 AND run_usec > 0
ORDER BY ended DESC NULLS LAST, id DESC
LIMIT sqlc.arg(count)::bigint;

-- name: NewestPassingStalls :many
SELECT longest_stall_usec FROM process_runs
WHERE repository = sqlc.arg(repository) AND command_key = sqlc.arg(command_key)
    AND exit = 0 AND killed = 0 AND longest_stall_usec IS NOT NULL
ORDER BY ended DESC NULLS LAST, id DESC
LIMIT sqlc.arg(count)::bigint;

-- name: ListCommandRuns :many
SELECT * FROM process_runs WHERE repository = sqlc.arg(repository) AND command_key = sqlc.arg(command_key)
ORDER BY ended DESC NULLS LAST, id DESC
LIMIT sqlc.arg(count)::bigint;

-- name: GetGrantRun :one
SELECT * FROM process_runs WHERE "grant" = sqlc.arg('grant')
ORDER BY COALESCE(ended, started) DESC NULLS LAST, id DESC
LIMIT 1;

-- name: GetStoppedRun :one
SELECT * FROM process_runs WHERE "grant" = sqlc.arg('grant') AND stop_choice = 'stop'
ORDER BY COALESCE(ended, started) DESC NULLS LAST, id DESC
LIMIT 1;

-- name: ListInstanceRuns :many
SELECT * FROM process_runs WHERE machine_instance = sqlc.arg(instance) AND started >= sqlc.arg(from_ms) AND started <= sqlc.arg(to_ms)
ORDER BY started NULLS FIRST, id;

-- name: AddCommandRun :one
INSERT INTO command_runs (caller, host, dir, repository, argv, run, limit_seconds, state, grant_id, holder, machine,
    launched, created, end_state, exit, reason, stdout, stderr, stdout_from, stderr_from, ended, legacy_watch)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22)
RETURNING id;

-- name: RecordCommandLaunch :execrows
UPDATE command_runs SET state = 'running', machine = sqlc.arg(machine), grant_id = sqlc.arg(grant_id),
    holder = sqlc.arg(holder), launched = sqlc.arg(launched), source_stamp = sqlc.arg(source_stamp)
WHERE state <> 'ended' AND ((id = sqlc.arg(id) AND producer IS NULL) OR producer = sqlc.arg(id));

-- name: RecordCommandEnd :execrows
UPDATE command_runs SET state = 'ended', end_state = sqlc.arg(end_state), exit = sqlc.arg(exit),
    reason = sqlc.arg(reason), stdout = sqlc.arg(stdout), stderr = sqlc.arg(stderr),
    stdout_from = sqlc.arg(stdout_from), stderr_from = sqlc.arg(stderr_from), ended = sqlc.arg(ended)
WHERE id = sqlc.arg(id) AND producer IS NULL AND state <> 'ended';

-- name: CommandRunByID :one
SELECT * FROM command_runs WHERE id = $1;

-- name: OpenCommandRuns :many
SELECT * FROM command_runs WHERE producer IS NULL AND state <> 'ended' ORDER BY created NULLS FIRST, id;

-- name: UpsertHostReport :exec
INSERT INTO host_reports (host, heard, heartbeat) VALUES ($1, $2, $3)
ON CONFLICT (host) DO UPDATE SET heard = excluded.heard, heartbeat = excluded.heartbeat;

-- name: GetHostReport :one
SELECT * FROM host_reports WHERE host = $1;

-- name: ListHostReports :many
SELECT * FROM host_reports ORDER BY host;

-- name: InsertHostHealth :exec
INSERT INTO host_health (host, host_time, received, health) VALUES ($1, $2, $3, $4);

-- name: PruneHostHealth :exec
DELETE FROM host_health WHERE received < $1;

-- name: GetNewestHostHealth :one
SELECT * FROM host_health WHERE host = $1 ORDER BY id DESC LIMIT 1;

-- name: ListNewestHostHealth :many
SELECT * FROM host_health WHERE id IN (SELECT MAX(id) FROM host_health GROUP BY host) ORDER BY host;

-- name: ListHostHealthBetween :many
SELECT * FROM host_health WHERE host = sqlc.arg(host) AND received >= sqlc.arg(from_unix) AND received <= sqlc.arg(to_unix)
ORDER BY received, id;

-- name: InsertInboxItem :one
INSERT INTO host_inbox (host, kind, work, queued, owner_epic, owner_seq) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id;

-- name: ListUnsettledInbox :many
SELECT * FROM host_inbox WHERE host = $1 AND settled IS NULL ORDER BY id;

-- name: ListInboxOfKind :many
SELECT * FROM host_inbox WHERE host = $1 AND kind = $2 ORDER BY id;

-- name: ListSettledInboxOfKindBefore :many
SELECT * FROM host_inbox WHERE host = sqlc.arg(host) AND kind = sqlc.arg(kind) AND id < sqlc.arg(before)
    AND settled IS NOT NULL ORDER BY id DESC LIMIT sqlc.arg(page)::bigint;

-- name: ListInboxOfKindBetween :many
SELECT * FROM host_inbox WHERE host = sqlc.arg(host) AND kind = sqlc.arg(kind)
    AND id >= sqlc.arg(from_id) AND id <= sqlc.arg(to_id) ORDER BY id;

-- name: ListInboxItemsOfFollows :many
SELECT * FROM host_inbox WHERE host = sqlc.arg(host)
    AND follow = ANY(ARRAY(SELECT json_array_elements_text(sqlc.arg(follows)::text::json))) ORDER BY id;

-- name: MarkInboxTaken :exec
UPDATE host_inbox SET taken = $1 WHERE host = $2 AND id = $3;

-- name: ClaimInboxItem :exec
UPDATE host_inbox SET taken = $1 WHERE host = $2 AND id = $3 AND taken IS NULL AND settled IS NULL;

-- name: SettleInboxItem :execrows
UPDATE host_inbox SET settled = $1, result = $2 WHERE host = $3 AND id = $4 AND settled IS NULL;

-- name: DeleteClearedInboxItem :execrows
DELETE FROM host_inbox WHERE host = sqlc.arg(host) AND id = sqlc.arg(id) AND settled IS NULL
    AND kind IN (sqlc.arg(git_kind), sqlc.arg(file_kind));

-- name: GetInboxItem :one
SELECT * FROM host_inbox WHERE host = $1 AND id = $2;

-- name: InsertFollowInboxItem :one
INSERT INTO host_inbox (host, kind, work, queued, follow) VALUES ($1, $2, $3, $4, $5) RETURNING id;

-- name: ReplaceUntakenCursor :one
UPDATE host_inbox SET work = $1 WHERE host = $2 AND kind = $3 AND follow = $4 AND taken IS NULL AND settled IS NULL RETURNING id;

-- name: ReplaceUnsettledInboxWork :execrows
UPDATE host_inbox SET work = $1 WHERE host = $2 AND id = $3 AND settled IS NULL;

-- name: InboxStats :many
SELECT host, CAST(COUNT(*) AS BIGINT) AS untaken, CAST(MIN(queued) AS BIGINT) AS oldest
FROM host_inbox WHERE taken IS NULL GROUP BY host ORDER BY host;

-- name: ListUnsettledInboxAll :many
SELECT * FROM host_inbox WHERE settled IS NULL ORDER BY host, id;

-- name: ListUnsettledInboxAllByID :many
SELECT * FROM host_inbox WHERE settled IS NULL ORDER BY id;

-- name: PruneSettledInbox :execrows
DELETE FROM host_inbox WHERE host_inbox.id IN (
    SELECT settled_items.id FROM host_inbox AS settled_items
    WHERE settled_items.settled IS NOT NULL AND settled_items.settled < sqlc.arg(cutoff)
    LIMIT sqlc.arg(batch)::bigint
);

-- name: InsertHostCall :one
INSERT INTO epic_host_calls (epic, seq, call, key, host, started_at)
VALUES (
    sqlc.arg(epic),
    (SELECT CAST(COALESCE(MAX(seq), 0) + 1 AS BIGINT) FROM epic_host_calls WHERE epic = sqlc.arg(epic)),
    sqlc.arg(call), sqlc.arg(key), sqlc.arg(host), sqlc.arg(started_at)
)
RETURNING seq;

-- name: EndHostCall :execrows
UPDATE epic_host_calls
SET ended_at = sqlc.arg(ended_at), outcome = sqlc.arg(outcome), detail = sqlc.arg(detail), result = sqlc.arg(result)
WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq) AND outcome = '';

-- name: ListOpenHostCalls :many
SELECT * FROM epic_host_calls WHERE outcome = '' ORDER BY epic, seq;

-- name: GetOpenHostCall :one
SELECT * FROM epic_host_calls WHERE epic = sqlc.arg(epic) AND outcome = '' ORDER BY seq DESC LIMIT 1;

-- name: GetHostCall :one
SELECT * FROM epic_host_calls WHERE epic = sqlc.arg(epic) AND seq = sqlc.arg(seq);

-- name: GetHostCallResult :one
SELECT * FROM epic_host_calls
WHERE epic = sqlc.arg(epic) AND key = sqlc.arg(key) AND outcome = 'done'
ORDER BY seq DESC LIMIT 1;

-- name: EndOpenHostCalls :exec
UPDATE epic_host_calls SET ended_at = sqlc.arg(ended_at), outcome = 'failed', detail = sqlc.arg(detail)
WHERE outcome = '' AND NOT EXISTS (
    SELECT 1 FROM host_inbox
    WHERE host_inbox.owner_epic = epic_host_calls.epic AND host_inbox.owner_seq = epic_host_calls.seq
        AND host_inbox.settled IS NULL AND host_inbox.kind <> sqlc.arg(follow_kind)
);

-- name: GetEpicRepository :one
SELECT repository FROM epics WHERE id = sqlc.arg(id);

-- name: InsertFailureItemOnce :exec
INSERT INTO failure_items (repository, package, test, file, sign, kind, description, state, words, created, changed)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) ON CONFLICT DO NOTHING;

-- name: GetFailureItemID :one
SELECT id FROM failure_items
WHERE repository = sqlc.arg(repository) AND package = sqlc.arg(package) AND test = sqlc.arg(test)
  AND file = sqlc.arg(file) AND sign = sqlc.arg(sign) AND kind = sqlc.arg(kind);

-- name: GetFailureItem :one
SELECT * FROM failure_items WHERE id = sqlc.arg(id);

-- name: ListFailureItems :many
SELECT * FROM failure_items
WHERE (CAST(sqlc.arg(repository) AS TEXT) = '' OR repository = CAST(sqlc.arg(repository) AS TEXT))
  AND (CAST(sqlc.arg(state) AS TEXT) = '' OR state = CAST(sqlc.arg(state) AS TEXT))
ORDER BY changed DESC, id DESC;

-- name: CountOpenFailureItems :one
SELECT COUNT(*) FROM failure_items WHERE repository = sqlc.arg(repository) AND state = 'open';

-- name: CountFailureOccurrences :one
SELECT COUNT(*) FROM failure_occurrences WHERE item = sqlc.arg(item);

-- name: InsertFailureOccurrenceOnce :execrows
INSERT INTO failure_occurrences (item, epic, source, commit_id, ruling, key_lines, description, created)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT DO NOTHING;

-- name: ListFailureOccurrences :many
SELECT * FROM failure_occurrences WHERE item = sqlc.arg(item) ORDER BY created, id;

-- name: GetNewestFailureOccurrence :one
SELECT * FROM failure_occurrences WHERE item = sqlc.arg(item) ORDER BY created DESC, id DESC LIMIT 1;

-- name: SetFailureItem :exec
UPDATE failure_items SET state = sqlc.arg(state), words = sqlc.arg(words), changed = sqlc.arg(changed),
    fixing_epic = sqlc.arg(fixing_epic), maker = sqlc.arg(maker), maker_quote = sqlc.arg(maker_quote),
    maker_reason = sqlc.arg(maker_reason), maker_session = sqlc.arg(maker_session),
    maker_design = sqlc.arg(maker_design), maker_delegation = sqlc.arg(maker_delegation)
WHERE id = sqlc.arg(id);

-- name: GetDesignDelegation :one
SELECT * FROM design_delegations WHERE design = sqlc.arg(design) AND seq = sqlc.arg(seq);

-- name: JoinFailureItem :exec
UPDATE failure_items SET state = sqlc.arg(state), words = sqlc.arg(words), description = sqlc.arg(description),
    changed = sqlc.arg(changed)
WHERE id = sqlc.arg(id);

-- name: GetNewestContractRepository :one
SELECT repository FROM contract_versions WHERE contract = sqlc.arg(contract) ORDER BY version DESC LIMIT 1;

-- name: ListFailureOccurrencesAfter :many
SELECT * FROM failure_occurrences WHERE item = sqlc.arg(item) AND created > sqlc.arg(after) ORDER BY created, id;

-- name: ListEpicReportedOpenFailureItems :many
SELECT * FROM failure_items
WHERE repository = sqlc.arg(repository) AND state = 'open'
  AND id IN (SELECT item FROM failure_occurrences WHERE failure_occurrences.epic = sqlc.arg(epic))
ORDER BY (SELECT COUNT(*) FROM failure_occurrences WHERE item = failure_items.id) DESC, changed DESC, id DESC;

-- name: RenameEpicHosts :execrows
UPDATE epics SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: RenameStepHosts :execrows
UPDATE steps SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: RenameDesignHosts :execrows
UPDATE designs SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: RenameSessionHosts :execrows
UPDATE sessions SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: RenameEpicHostCalls :execrows
UPDATE epic_host_calls SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: RenameGrantHosts :execrows
UPDATE grants SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: RenameGrantClientHosts :execrows
UPDATE grants SET client_host = sqlc.arg(to_host) WHERE client_host = sqlc.arg(from_host);

-- name: DeleteRenamedDuplicateHolds :exec
DELETE FROM holds WHERE holds.host = sqlc.arg(from_host)
    AND EXISTS (SELECT 1 FROM holds AS named WHERE named.host = sqlc.arg(to_host) AND named.member = holds.member);

-- name: RenameHolds :execrows
UPDATE holds SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: DeleteRenamedDuplicateGrantMembers :exec
DELETE FROM grant_members WHERE grant_members.host = sqlc.arg(from_host)
    AND EXISTS (SELECT 1 FROM grant_members AS named WHERE named.host = sqlc.arg(to_host) AND named.member = grant_members.member);

-- name: RenameGrantMembers :execrows
UPDATE grant_members SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: RenamePendingNotices :execrows
UPDATE pending_notices SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: RenameNoticeHistory :execrows
UPDATE notice_history SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: DeleteRenamedDuplicatePushes :exec
DELETE FROM pushed_notices WHERE pushed_notices.host = sqlc.arg(from_host)
    AND EXISTS (SELECT 1 FROM pushed_notices AS named WHERE named.host = sqlc.arg(to_host)
        AND named.pane = pushed_notices.pane AND named.session = pushed_notices.session);

-- name: RenamePushedNotices :execrows
UPDATE pushed_notices SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: DeleteRenamedDuplicatePutOffs :exec
DELETE FROM put_off_questions WHERE put_off_questions.host = sqlc.arg(from_host)
    AND EXISTS (SELECT 1 FROM put_off_questions AS named WHERE named.host = sqlc.arg(to_host)
        AND named.kind = put_off_questions.kind AND named.session_id = put_off_questions.session_id
        AND named.question = put_off_questions.question);

-- name: RenamePutOffs :execrows
UPDATE put_off_questions SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: InsertUser :exec
INSERT INTO users (login, created) VALUES ($1, $2);

-- name: GetUser :one
SELECT * FROM users WHERE login = $1;

-- name: InsertDevice :exec
INSERT INTO devices (id, "user", kind, name, created, last_seen) VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetDevice :one
SELECT * FROM devices WHERE id = $1;

-- name: InsertDeviceInboxItem :one
INSERT INTO device_inbox (device, kind, item, queued) VALUES ($1, $2, $3, $4) RETURNING id;

-- name: ListUnsettledDeviceInbox :many
SELECT * FROM device_inbox WHERE device = $1 AND settled IS NULL ORDER BY id;

-- name: InsertUserIfMissing :exec
INSERT INTO users (login, created) VALUES ($1, $2) ON CONFLICT (login) DO NOTHING;

-- name: UpsertDevice :execrows
INSERT INTO devices (id, "user", kind, name, created, last_seen) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (id)
DO UPDATE SET kind = excluded.kind, name = excluded.name, last_seen = excluded.last_seen
WHERE devices."user" = excluded."user";

-- name: TouchDevice :execrows
UPDATE devices SET last_seen = $1 WHERE id = $2;

-- name: ListDevicesOf :many
SELECT * FROM devices WHERE "user" = $1 ORDER BY id;

-- name: ListDeviceItemsAfter :many
SELECT * FROM device_inbox WHERE device = $1 AND settled IS NULL AND id > $2 ORDER BY id LIMIT sqlc.arg('limit')::bigint;

-- name: SettleDeviceItem :execrows
UPDATE device_inbox SET settled = sqlc.arg(settled)
WHERE device = sqlc.arg(device) AND kind = sqlc.arg(kind) AND item = sqlc.arg(item) AND settled IS NULL;

-- name: SettleDeviceItemsThrough :many
UPDATE device_inbox SET settled = sqlc.arg(settled)
WHERE device = sqlc.arg(device) AND id <= sqlc.arg(through) AND settled IS NULL
RETURNING *;

-- name: DeleteForgottenDeviceItems :execrows
-- open is a JSON array of the device ids to keep. Pass [] for none: a JSON null matches no row, so nothing is deleted.
DELETE FROM device_inbox WHERE id IN (
    SELECT device_inbox.id FROM device_inbox
    JOIN devices ON devices.id = device_inbox.device
    WHERE devices.last_seen < sqlc.arg(cutoff)
      AND devices.id NOT IN (SELECT value FROM json_array_elements_text(sqlc.arg(open)::text::json) AS item(value))
    LIMIT sqlc.arg(max_rows)::bigint
);

-- name: DeleteForgottenDevices :execrows
-- open is a JSON array of the device ids to keep. Pass [] for none: a JSON null matches no row, so nothing is deleted.
DELETE FROM devices WHERE id IN (
    SELECT devices.id FROM devices
    WHERE devices.last_seen < sqlc.arg(cutoff)
      AND devices.id NOT IN (SELECT value FROM json_array_elements_text(sqlc.arg(open)::text::json) AS item(value))
      AND NOT EXISTS (SELECT 1 FROM device_inbox WHERE device_inbox.device = devices.id)
    LIMIT sqlc.arg(max_rows)::bigint
);

-- name: DeleteAckedDeviceItems :execrows
DELETE FROM device_inbox WHERE id IN (
    SELECT device_inbox.id FROM device_inbox
    WHERE device_inbox.settled IS NOT NULL AND device_inbox.settled < sqlc.arg(cutoff)
    LIMIT sqlc.arg(max_rows)::bigint
);

-- name: InsertClientMessage :exec
INSERT INTO client_messages (id, device, device_seq, kind, target, body, received, state, state_at, code, reason, work,
    queued, told)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14);

-- name: GetClientMessage :one
SELECT * FROM client_messages WHERE id = $1;

-- name: SetClientMessageWork :exec
UPDATE client_messages SET work = sqlc.arg(work) WHERE id = sqlc.arg(id);

-- name: GetClientMessageOfWork :one
SELECT id FROM client_messages WHERE work = sqlc.arg(work);

-- name: GetClientMessageOfDeviceSeq :one
SELECT id FROM client_messages WHERE device = sqlc.arg(device) AND device_seq = sqlc.arg(device_seq);

-- name: GetClientMessageWithResult :one
SELECT sqlc.embed(client_messages), host_inbox.result
FROM client_messages LEFT JOIN host_inbox ON host_inbox.id = client_messages.work AND host_inbox.settled IS NOT NULL
WHERE client_messages.id = sqlc.arg(id);

-- name: GetClientMessageWithResultOfWork :one
SELECT sqlc.embed(client_messages), host_inbox.result
FROM client_messages LEFT JOIN host_inbox ON host_inbox.id = client_messages.work AND host_inbox.settled IS NOT NULL
WHERE client_messages.work = sqlc.arg(work);

-- name: ListPendingClientMessages :many
SELECT sqlc.embed(client_messages), host_inbox.result
FROM client_messages LEFT JOIN host_inbox ON host_inbox.id = client_messages.work AND host_inbox.settled IS NOT NULL
WHERE client_messages.state NOT IN ('delivered', 'failed')
ORDER BY client_messages.source_ordinal;

-- name: ListUntoldClientMessages :many
SELECT sqlc.embed(client_messages), host_inbox.result
FROM client_messages LEFT JOIN host_inbox ON host_inbox.id = client_messages.work AND host_inbox.settled IS NOT NULL
WHERE client_messages.told = 0
ORDER BY client_messages.source_ordinal;

-- name: SetClientMessageBegun :exec
UPDATE client_messages SET begun = sqlc.arg(begun) WHERE id = sqlc.arg(id);

-- name: ChangeClientMessageState :execrows
UPDATE client_messages SET state = sqlc.arg(state), code = sqlc.arg(code), reason = sqlc.arg(reason),
    state_at = sqlc.arg(state_at), told = 0
WHERE id = sqlc.arg(id);

-- name: SetClientMessageTold :execrows
UPDATE client_messages SET told = 1 WHERE id = sqlc.arg(id);

-- name: InsertAlertAck :exec
INSERT INTO alert_acks (alert, device, delivered, seen) VALUES ($1, $2, $3, $4);

-- name: GetAlertAck :one
SELECT * FROM alert_acks WHERE alert = $1 AND device = $2;

-- name: InsertAlertPush :exec
INSERT INTO alert_pushes (alert, device, endpoint, published, accepted) VALUES ($1, $2, $3, $4, $5);

-- name: ListAlertPushes :many
SELECT * FROM alert_pushes WHERE alert = $1 AND device = $2 ORDER BY endpoint;

-- name: InsertConversationAck :exec
INSERT INTO conversation_acks (device, conversation, transcript, seq, at) VALUES ($1, $2, $3, $4, $5);

-- name: GetConversationAck :one
SELECT * FROM conversation_acks WHERE device = $1 AND conversation = $2 AND transcript = $3;

-- name: UpsertConversationAck :exec
INSERT INTO conversation_acks (device, conversation, transcript, seq, at) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (device, conversation, transcript) DO UPDATE SET seq = excluded.seq, at = excluded.at
WHERE excluded.seq > conversation_acks.seq;

-- name: SetNoticeHistoryAlert :exec
UPDATE notice_history SET alert_id = sqlc.arg(alert_id), "user" = sqlc.arg('user'), quiet = sqlc.arg(quiet)
WHERE id = sqlc.arg(id);

-- name: ClearNoticeHistoryAlert :exec
UPDATE notice_history SET cleared = sqlc.arg(cleared), cleared_reason = sqlc.arg(cleared_reason)
WHERE alert_id = sqlc.arg(alert_id);

-- name: SetPendingNoticeAlertID :exec
UPDATE pending_notices SET alert_id = sqlc.arg(alert_id) WHERE id = sqlc.arg(id);

-- name: SetPaneSendMessage :exec
UPDATE pane_sends SET message = sqlc.arg(message) WHERE id = sqlc.arg(id);

-- name: InsertAlertNoticeHistory :exec
INSERT INTO notice_history (host, pane, session, epic, alert, account, design, design_epic, design_contract, design_question, design_step, state, title, body, block, block_ref, time, message, alert_id, "user", quiet)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21);

-- name: GetAlertNoticeHistory :one
SELECT * FROM notice_history WHERE alert_id = $1 AND alert_id <> '';

-- name: ListOpenAlertNoticeHistory :many
SELECT * FROM notice_history WHERE alert_id <> '' AND cleared = 0 ORDER BY time, id;

-- name: GetNewestAlertNoticeHistory :one
SELECT * FROM notice_history
WHERE alert_id <> '' AND host = $1 AND pane = $2 AND session = $3 AND epic = $4 AND alert = $5 AND account = $6
    AND design = $7 AND design_epic = $8 AND design_contract = $9 AND design_question = $10 AND design_step = $11
ORDER BY id DESC LIMIT 1;

-- name: SetAlertNoticeHistoryBody :exec
UPDATE notice_history SET body = $1 WHERE alert_id = $2 AND alert_id <> '';

-- name: MarkAlertNoticeHistoryRead :exec
UPDATE notice_history SET read = TRUE WHERE alert_id = $1 AND cleared = 0;

-- name: ClearAlertNoticeHistory :execrows
UPDATE notice_history SET cleared = $1, cleared_reason = $2 WHERE alert_id = $3 AND cleared = 0;

-- name: UpsertAlertAck :execrows
INSERT INTO alert_acks (alert, device, delivered, seen) VALUES (sqlc.arg(alert), sqlc.arg(device), sqlc.narg(delivered), sqlc.narg(seen))
ON CONFLICT (alert, device) DO UPDATE SET
    delivered = CASE WHEN alert_acks.delivered IS NULL THEN excluded.delivered
        WHEN excluded.delivered IS NULL THEN alert_acks.delivered
        ELSE LEAST(alert_acks.delivered, excluded.delivered) END,
    seen = CASE WHEN alert_acks.seen IS NULL THEN excluded.seen
        WHEN excluded.seen IS NULL THEN alert_acks.seen
        ELSE LEAST(alert_acks.seen, excluded.seen) END
WHERE (excluded.delivered IS NOT NULL AND (alert_acks.delivered IS NULL OR excluded.delivered < alert_acks.delivered))
    OR (excluded.seen IS NOT NULL AND (alert_acks.seen IS NULL OR excluded.seen < alert_acks.seen));

-- name: ListAlertAcks :many
SELECT alert, device, CAST(COALESCE(delivered, 0) AS BIGINT) AS delivered, CAST(COALESCE(seen, 0) AS BIGINT) AS seen
FROM alert_acks WHERE alert = $1 ORDER BY device;

-- name: InsertAlertPushIfNew :execrows
INSERT INTO alert_pushes (alert, device, endpoint, published, accepted) VALUES ($1, $2, $3, $4, NULL)
ON CONFLICT (alert, device, endpoint) DO NOTHING;

-- name: SetAlertPushAccepted :exec
UPDATE alert_pushes SET accepted = $1 WHERE alert = $2 AND device = $3 AND endpoint = $4 AND accepted IS NULL;

-- name: ListAlertPushesByAlert :many
SELECT alert, device, endpoint, published, CAST(COALESCE(accepted, 0) AS BIGINT) AS accepted
FROM alert_pushes WHERE alert = $1 ORDER BY device, endpoint;

-- name: ListUnacceptedAlertPushes :many
SELECT alert, device, endpoint, published FROM alert_pushes WHERE accepted IS NULL ORDER BY alert, device, endpoint;

-- name: ListUsers :many
SELECT login FROM users ORDER BY login;
