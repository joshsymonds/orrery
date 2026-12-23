-- The queries of standalone steps, with the caller events, pending work and due resumes a step writes, and the
-- session queries that read a step's workspace or agent.

-- name: GetPaneSession :one
SELECT id FROM sessions WHERE kind = '' AND server = $1 AND pane = $2 AND host = $3 ORDER BY id LIMIT 1;

-- name: GetSessionClaude :one
SELECT usage_key FROM session_usage_keys WHERE id = $1;

-- name: ListSessionUsesOfClaudeSessions :many
SELECT session_usage_keys.usage_key, session_usage_keys.kind, CAST(COALESCE(steps.agent, '') AS TEXT) AS agent
FROM session_usage_keys LEFT JOIN steps ON steps.id = session_usage_keys.id
WHERE session_usage_keys.usage_key = ANY(sqlc.arg(usage_keys)::text[])
ORDER BY session_usage_keys.usage_key, session_usage_keys.id;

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

-- name: ListHostStepWorkspaces :many
SELECT workspace FROM steps WHERE host = $1 AND workspace <> '' ORDER BY id;

-- name: InsertStep :exec
INSERT INTO steps (id, agent, prompt, output_schema, workspace, revision, worktree, checkout_head, checkout_hash,
                   done_value, read_only, owned, started, checks, result, status, end_value, reason, ended,
                   loop_stage, loop_stage_from, agents, caller, host, purpose, role, prompt_bytes, prompt_sections)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, '[]', '', '', '', '', 0, $14, $15, $16, $17, $18, $19,
        $20, $21, $22);

-- name: GetStep :one
SELECT * FROM step_details WHERE id = $1;

-- name: ListSteps :many
SELECT * FROM step_details ORDER BY started, id;

-- name: ListOpenSteps :many
SELECT * FROM step_details WHERE end_value = '' ORDER BY id;

-- name: ListPendingCallerSteps :many
SELECT * FROM step_details AS steps
WHERE steps.end_value <> '' AND steps.caller <> '' AND steps.caller = $1
  AND NOT EXISTS (
      SELECT 1 FROM caller_events
      WHERE caller_events.event = 'step:' || steps.id AND caller_events.session = steps.caller
  )
ORDER BY steps.ended, steps.id;

-- name: ListStepListings :many
SELECT * FROM step_session_listings ORDER BY started, id;

-- name: ListOpenStepListings :many
SELECT * FROM step_session_listings WHERE end_value = '' ORDER BY started, id;

-- name: ListCallerStepListings :many
SELECT * FROM step_session_listings AS step_listings
WHERE step_listings.caller = sqlc.arg(caller)
  AND (step_listings.end_value = '' OR step_listings.id IN (
      SELECT recent.id FROM step_listings AS recent
      WHERE recent.caller = sqlc.arg(caller) AND recent.end_value <> ''
      ORDER BY recent.ended DESC, recent.id DESC
      LIMIT 20))
ORDER BY started, id;

-- name: UpdateStepReturn :exec
UPDATE steps
SET result = $1, checks = $2,
    loop_seq = (SELECT CAST(COALESCE(MAX(events.seq), 0) AS BIGINT) FROM events WHERE events.session_id = steps.id)
WHERE id = $3;

-- name: UpdateStepLoop :exec
UPDATE steps
SET loop_round = $1, loop_failures = $2, loop_owner_nudge = $3, loop_held = $4, loop_limited = $5, loop_limit_kind = $6,
    loop_limit_resets = $7, loop_stage = $8, loop_stage_from = $9
WHERE id = $10;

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

-- name: UpdateStepEnd :exec
UPDATE steps SET end_value = $1, status = $2, reason = $3, fault = $4, ended = $5 WHERE id = $6;

-- name: RenameStepHosts :execrows
UPDATE steps SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: SetStepPurpose :exec
UPDATE steps SET purpose = $1 WHERE id = $2 AND purpose = '';

-- name: GetStepRateLimit :one
SELECT * FROM engine_rate_limits
WHERE engine_rate_limits.session_id = sqlc.arg(id) AND engine_rate_limits.status = 'rejected'
  AND engine_rate_limits.at >= COALESCE((
      SELECT prompts.at FROM events AS prompts
      WHERE prompts.session_id = sqlc.arg(id) AND prompts.kind = 'engine_prompt'
      ORDER BY prompts.seq DESC
      LIMIT 1
  ), 0);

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

-- name: ListStuckStepDueResumes :many
SELECT due_resumes.* FROM due_resumes
WHERE due_resumes.state = 'due' AND due_resumes.stuck = 1 AND due_resumes.kind = 'step'
ORDER BY due_resumes.target;

-- name: MarkDueResumeTold :exec
UPDATE due_resumes SET told = 1 WHERE id = $1;

-- name: GetDueResume :one
SELECT * FROM due_resumes WHERE id = $1;

-- name: ListDueResumes :many
SELECT * FROM due_resumes WHERE state = 'due' ORDER BY resets, id;

-- name: CloseDueResume :exec
UPDATE due_resumes SET state = 'done' WHERE id = $1;

-- name: CloseDueResumesOf :exec
UPDATE due_resumes SET state = 'done' WHERE kind = $1 AND target = $2;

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
