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

-- name: NewestEventSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS BIGINT) AS seq FROM events;

-- name: OldestEventSeq :one
SELECT CAST(COALESCE(MIN(seq), 0) AS BIGINT) AS seq FROM events;

-- name: EventPageAfter :many
SELECT seq, session_id, kind, at, payload, write_id, answered FROM events WHERE seq > $1 ORDER BY seq LIMIT sqlc.arg('limit')::bigint;

-- name: ListPrunableEventSeqs :many
SELECT pruned.seq FROM events AS pruned
WHERE pruned.seq > sqlc.arg(after_seq) AND pruned.seq < sqlc.arg(newest)
    AND pruned.at < sqlc.arg(cutoff)
    AND NOT (pruned.kind IN ('engine_prompt', 'engine_block')
        AND EXISTS (SELECT 1 FROM sessions WHERE id = pruned.session_id AND kind = 'service'))
    AND NOT (pruned.kind = 'session_placement' AND EXISTS (SELECT 1 FROM sessions WHERE id = pruned.session_id)
        AND NOT EXISTS (SELECT 1 FROM events AS later WHERE later.session_id = pruned.session_id
            AND later.kind = pruned.kind AND later.seq > pruned.seq))
ORDER BY pruned.seq LIMIT sqlc.arg(batch)::bigint;

-- Keep the age recheck as a filter (IS TRUE). An index condition on at can
-- build a bitmap over all expired history before intersecting it with the batch.
-- name: PruneEvents :exec
DELETE FROM events AS pruned
WHERE pruned.seq = ANY(sqlc.arg(seqs)::bigint[])
    AND (pruned.at < sqlc.arg(cutoff)) IS TRUE
    AND pruned.seq < (SELECT MAX(newest.seq) FROM events AS newest)
    AND NOT (pruned.kind IN ('engine_prompt', 'engine_block')
        AND EXISTS (SELECT 1 FROM sessions WHERE id = pruned.session_id AND kind = 'service'))
    AND NOT (pruned.kind = 'session_placement' AND EXISTS (SELECT 1 FROM sessions WHERE id = pruned.session_id)
        AND NOT EXISTS (SELECT 1 FROM events AS later WHERE later.session_id = pruned.session_id
            AND later.kind = pruned.kind AND later.seq > pruned.seq));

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

-- name: RenameSessionHosts :execrows
UPDATE sessions SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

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

-- name: GetPlacedSession :one
SELECT * FROM placed_sessions WHERE id = $1;

-- name: ListEngineSessions :many
SELECT * FROM placed_sessions WHERE kind IN ('engine','step') ORDER BY id;

-- name: GetPlacedEngineSession :one
SELECT * FROM placed_sessions WHERE id = $1 AND kind IN ('engine','step');

-- name: ListHeadlessSessions :many
SELECT
    sessions.id, sessions.dir, sessions.state, sessions.changed, sessions.seen, sessions.question, sessions.reason,
    sessions.title, sessions.headline, sessions.conversation_summary, sessions.host, sessions.started, sessions.placement_reason,
    sessions.claude_session, sessions.harness, sessions.model, sessions.effort,
    sessions.latest_reply AS reply,
    sessions.newest_reply_at AS newest_reply,
    sessions.first_prompt_text AS first_prompt,
    sessions.latest_request_id AS request_id, goals.data AS goal_data
FROM placed_sessions sessions LEFT JOIN goals ON goals.session_id = sessions.id
WHERE sessions.kind = 'engine'
  AND EXISTS (SELECT 1 FROM events WHERE events.session_id = sessions.id AND events.at >= sqlc.arg(cutoff))
ORDER BY sessions.id;

-- name: UpdateEngineSession :execrows
UPDATE sessions
SET state = $1, changed = $2, seen = $3, question = $4, claude_session = $5, reason = $6, held = $7, model = $8, native_thread = $9
WHERE id = $10 AND kind IN ('engine', 'step', 'service');

-- name: SetSessionLatestReply :exec
UPDATE sessions
SET latest_reply = sqlc.arg(latest_reply),
    -- A service can answer again in the same second as the last read.
    -- Keep the reply unread in the second-resolution public projection.
    seen = CASE WHEN kind = 'service' AND seen = CAST(sqlc.arg(at) AS BIGINT)::text
                THEN (CAST(sqlc.arg(at) AS BIGINT) - 1)::text ELSE seen END,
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
SELECT events.write_id, CAST((orrery_internal.project_json(events.payload) #>> '{text}') AS TEXT) AS text,
       CASE WHEN orrery_internal.project_json(events.payload)->>'sender' = 'event'
            THEN COALESCE(orrery_internal.project_json(events.payload)->>'promptId','') ELSE '' END::text AS event_id FROM events
WHERE events.session_id = sqlc.arg(id) AND events.kind = 'engine_prompt' AND events.write_id <> ''
  AND (events.seq > (SELECT sessions.prompts_from FROM sessions WHERE sessions.id = sqlc.arg(id))
       OR events.write_id IN (SELECT value FROM json_array_elements_text((SELECT sessions.carried FROM sessions WHERE sessions.id = sqlc.arg(id))::json) AS item(value)))
  AND NOT EXISTS (SELECT 1 FROM prompt_states ps WHERE ps.session_id=events.session_id
                  AND ps.write_id=events.write_id AND (ps.state='canceled' OR
                       (ps.state='discarded' AND NOT sqlc.arg(include_discarded)::boolean)))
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
  AND (sqlc.arg(written)::text[] IS NULL OR prompts.write_id = ANY(sqlc.arg(written)::text[]))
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
          WHERE owners.session_id = sessions.id AND ((owners.kind = 'engine_prompt'
            AND COALESCE((orrery_internal.project_json(owners.payload) #>> '{sender}'), '') IN ('owner', 'engine'))
            OR (owners.kind = 'engine_changed' AND orrery_internal.project_json(owners.payload) #>> '{fields,goalResumed}' = 'true'))
      ), 0)
)
ORDER BY sessions.id;

-- name: UpsertPendingNotice :exec
INSERT INTO pending_notices (id, pane, session, state, time, phase, due, delay_served, watch_logged, source_kind, source, silent, host, alert_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
ON CONFLICT (id) DO UPDATE SET pane = excluded.pane, session = excluded.session, state = excluded.state,
    time = excluded.time, phase = excluded.phase, due = excluded.due, delay_served = excluded.delay_served,
    watch_logged = excluded.watch_logged, source_kind = excluded.source_kind, source = excluded.source,
    silent = excluded.silent, host = excluded.host, alert_id = excluded.alert_id;

-- name: NameUnhostedPaneNotices :execrows
UPDATE pending_notices SET host = sqlc.arg(host) WHERE pane <> '' AND host = '';

-- name: RenamePendingNotices :execrows
UPDATE pending_notices SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: RaiseNoticeIDFloor :exec
UPDATE pending_notice_ids SET high = GREATEST(high, sqlc.arg(id)) WHERE id = 1;

-- name: DeletePendingNotice :exec
DELETE FROM pending_notices WHERE id = $1;

-- name: ListPendingNotices :many
SELECT * FROM pending_notices ORDER BY id;

-- name: GetNoticeIDFloor :one
SELECT high FROM pending_notice_ids WHERE id = 1;

-- name: NameUnhostedPaneHistory :execrows
UPDATE notice_history SET host = sqlc.arg(host) WHERE pane <> '' AND host = '';

-- name: RenameNoticeHistory :execrows
UPDATE notice_history SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

-- name: UpdateUnreadNoticeHistory :execrows
UPDATE notice_history SET state = $1, title = $2, body = $3, block = $4, block_ref = $5, time = $6
WHERE id = (
    SELECT newest.id FROM notice_history AS newest
    WHERE newest.host = $7 AND newest.pane = $8 AND newest.session = $9 AND newest.alert = $10 AND newest.account = $11
    ORDER BY newest.id DESC LIMIT 1
) AND read = FALSE;

-- name: InsertNoticeHistory :exec
INSERT INTO notice_history (host, pane, session, alert, account, state, title, body, block, block_ref, time)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- name: MarkNoticeHistoryRead :exec
UPDATE notice_history SET read = TRUE
WHERE host = $1 AND pane = $2 AND session = $3 AND alert = $4 AND account = $5 AND time <= $6;

-- name: CountUnreadNoticeHistory :one
SELECT COUNT(*) FROM notice_history
WHERE host = $1 AND pane = $2 AND session = $3 AND alert = $4 AND account = $5 AND read = FALSE;

-- name: MarkAllNoticeHistoryRead :exec
UPDATE notice_history SET read = TRUE;

-- name: ListNoticeHistorySince :many
SELECT * FROM notice_history WHERE time >= $1 ORDER BY time DESC, id DESC;

-- name: ListUnreadNoticeHistoryKeys :many
SELECT DISTINCT host, pane, session, alert, account
FROM notice_history
WHERE read = FALSE
ORDER BY host, pane, session, alert, account;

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

-- name: UpsertEngineRateLimit :exec
INSERT INTO engine_rate_limits (session_id, status, kind, resets_at, at) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (session_id)
DO UPDATE SET status = excluded.status, kind = excluded.kind, resets_at = excluded.resets_at, at = excluded.at;

-- name: DeleteEngineRateLimit :exec
DELETE FROM engine_rate_limits WHERE session_id = $1;

-- name: GetEngineRateLimit :one
SELECT * FROM engine_rate_limits WHERE session_id = $1;

-- name: ListBilledAccountSeats :many
SELECT id, seat FROM llm_accounts WHERE kind = 'billed' AND seat <> '' ORDER BY id;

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

-- name: DeleteRenamedDuplicatePutOffs :exec
DELETE FROM put_off_questions WHERE put_off_questions.host = sqlc.arg(from_host)
    AND EXISTS (SELECT 1 FROM put_off_questions AS named WHERE named.host = sqlc.arg(to_host)
        AND named.kind = put_off_questions.kind AND named.session_id = put_off_questions.session_id
        AND named.question = put_off_questions.question);

-- name: RenamePutOffs :execrows
UPDATE put_off_questions SET host = sqlc.arg(to_host) WHERE host = sqlc.arg(from_host);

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
INSERT INTO host_inbox (host, kind, work, queued) VALUES ($1, $2, $3, $4) RETURNING id;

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

-- name: GetDevice :one
SELECT * FROM devices WHERE id = $1;

-- name: InsertDeviceInboxItem :one
INSERT INTO device_inbox (device, kind, item, queued) VALUES ($1, $2, $3, $4) RETURNING id;

-- name: InsertDeviceInboxItemOnce :execrows
INSERT INTO device_inbox (device, kind, item, queued)
SELECT sqlc.arg(device), sqlc.arg(kind), sqlc.arg(item), sqlc.arg(queued)::bigint
WHERE NOT EXISTS (
    SELECT 1 FROM device_inbox AS earlier
    WHERE earlier.device = sqlc.arg(device) AND earlier.kind = sqlc.arg(kind) AND earlier.item = sqlc.arg(item)
);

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

-- name: UpsertConversationAck :exec
INSERT INTO conversation_acks (device, conversation, transcript, seq, at) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (device, conversation, transcript) DO UPDATE SET seq = excluded.seq, at = excluded.at
WHERE excluded.seq > conversation_acks.seq;

-- name: InsertAlertNoticeHistory :exec
INSERT INTO notice_history (host, pane, session, alert, account, state, title, body, block, block_ref, time, alert_id, "user", quiet)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14);

-- name: GetAlertNoticeHistory :one
SELECT * FROM notice_history WHERE alert_id = $1 AND alert_id <> '';

-- name: ListOpenAlertNoticeHistory :many
SELECT * FROM notice_history WHERE alert_id <> '' AND cleared = 0 ORDER BY time, id;

-- name: GetNewestAlertNoticeHistory :one
SELECT * FROM notice_history
WHERE alert_id <> '' AND host = $1 AND pane = $2 AND session = $3 AND alert = $4 AND account = $5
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
