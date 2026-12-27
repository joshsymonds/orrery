-- PostgreSQL 18 controller schema.
-- Run inside one transaction on an empty UTF-8 database with C collation.
CREATE SCHEMA orrery_internal;
-- Written only by fresh provisioning.
CREATE TABLE orrery_internal.controller_schema (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    version BIGINT NOT NULL,
    digest TEXT NOT NULL
);

-- Resolves a lost commit reply even when a crash reuses a transaction ID.
CREATE TABLE orrery_internal.commit_tokens (
    token TEXT PRIMARY KEY DEFAULT gen_random_uuid()::text
);

CREATE TABLE orrery_internal.stream_heads (
    stream TEXT PRIMARY KEY,
    high BIGINT NOT NULL CHECK (high >= 0)
);

-- Multi-stream writes reserve every counter in the same order, regardless
-- of their later statement order. Single-stream inserts lock on allocation.
CREATE FUNCTION orrery_internal.lock_streams(streams TEXT[]) RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
    key TEXT;
BEGIN
    FOR key IN SELECT DISTINCT unnest(streams) ORDER BY 1 LOOP
        INSERT INTO orrery_internal.stream_heads (stream, high)
        VALUES (key, 0) ON CONFLICT DO NOTHING;
        PERFORM 1 FROM orrery_internal.stream_heads WHERE stream = key FOR UPDATE;
    END LOOP;
END
$$;

-- Taking the row lock at the first insert holds the cursor until commit.
-- An aborted insert cannot leave an invisible earlier cursor behind.
CREATE FUNCTION orrery_internal.next_cursor(stream_name TEXT) RETURNS BIGINT
LANGUAGE sql VOLATILE AS $$
    INSERT INTO orrery_internal.stream_heads AS heads (stream, high)
    VALUES (stream_name, 1)
    ON CONFLICT (stream) DO UPDATE SET high = heads.high + 1
    RETURNING high
$$;

-- Stored JSON stays byte-for-byte intact. PostgreSQL cannot return a
-- zero byte in a text projection. Substitute U+FFFD only in the decoded
-- projection, preserving a literal "\u0000" preceded by an escaped slash.
CREATE FUNCTION orrery_internal.project_json(payload TEXT) RETURNS JSON
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
    SELECT CASE WHEN strpos(payload, '\u0000') = 0 THEN payload
        ELSE regexp_replace(payload, '(?<!\\)((?:\\\\)*)\\u0000', '\1' || chr(65533), 'g')
    END::json
$$;

CREATE TABLE sessions (
    id TEXT PRIMARY KEY,
    server TEXT NOT NULL,
    pane TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT '',
    changed TEXT NOT NULL DEFAULT '',
    seen TEXT NOT NULL DEFAULT '',
    question TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    label TEXT NOT NULL DEFAULT '',
    context TEXT NOT NULL DEFAULT '',
    tool TEXT NOT NULL DEFAULT '',
    claude_session TEXT NOT NULL DEFAULT '',
    transcript TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT '',
    dir TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    consumed BIGINT,
    replay_from BIGINT NOT NULL DEFAULT 0,
    background BOOLEAN NOT NULL DEFAULT FALSE,
    turn_output TEXT NOT NULL DEFAULT '',
    prompts_from BIGINT NOT NULL DEFAULT 0,
    title TEXT NOT NULL DEFAULT '',
    headline TEXT NOT NULL DEFAULT '',
    headline_at BIGINT NOT NULL DEFAULT 0,
    awaited BOOLEAN NOT NULL DEFAULT FALSE,
    latest_reply TEXT NOT NULL DEFAULT '',
    newest_reply_at BIGINT NOT NULL DEFAULT 0,
    first_prompt_text TEXT NOT NULL DEFAULT '',
    latest_request_id TEXT NOT NULL DEFAULT '',
    held BOOLEAN NOT NULL DEFAULT FALSE,
    host TEXT NOT NULL DEFAULT '',
    started BIGINT NOT NULL DEFAULT 0,
    conversation_summary TEXT NOT NULL DEFAULT '',
    carried TEXT NOT NULL DEFAULT '[]',
    harness TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    effort TEXT NOT NULL DEFAULT '',
    native_thread TEXT NOT NULL DEFAULT ''
);
-- The actual placement outlives both the launch event and any pending move.
CREATE TABLE session_placement_reasons (
    session_id TEXT PRIMARY KEY,
    reason TEXT NOT NULL
);
CREATE FUNCTION orrery_internal.delete_placement_reason() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    DELETE FROM session_placement_reasons WHERE session_id = OLD.id;
    RETURN OLD;
END
$$;
CREATE TRIGGER delete_placement_reason AFTER DELETE ON sessions
    FOR EACH ROW WHEN (OLD.kind IN ('engine', 'step'))
    EXECUTE FUNCTION orrery_internal.delete_placement_reason();

CREATE VIEW placed_sessions AS
SELECT sessions.*, CAST(COALESCE(r.reason, '') AS TEXT) AS placement_reason
FROM sessions LEFT JOIN session_placement_reasons r ON r.session_id = sessions.id
WHERE sessions.kind IN ('engine', 'step', 'service');

CREATE TABLE events (
    seq BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('events'),
    session_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    at BIGINT NOT NULL,
    payload TEXT NOT NULL,
    write_id TEXT NOT NULL DEFAULT '',
    answered TEXT
);
CREATE INDEX events_at ON events (at);
CREATE TABLE engine_text (
    session_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    block_index BIGINT NOT NULL,
    parent_tool_use_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    text TEXT NOT NULL,
    PRIMARY KEY (session_id, message_id, block_index, parent_tool_use_id)
);
CREATE INDEX events_session ON events (session_id, seq);
CREATE TABLE pending_notices (
    id BIGINT PRIMARY KEY,
    pane TEXT NOT NULL,
    session TEXT NOT NULL,
    state TEXT NOT NULL,
    time BIGINT NOT NULL,
    phase TEXT NOT NULL,
    due BIGINT NOT NULL,
    delay_served BOOLEAN NOT NULL,
    watch_logged BOOLEAN NOT NULL,
    source_kind TEXT NOT NULL,
    source BYTEA,
    silent BOOLEAN NOT NULL DEFAULT FALSE,
    host TEXT NOT NULL DEFAULT '',
    alert_id TEXT NOT NULL DEFAULT ''
);
CREATE TABLE pending_notice_ids (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    high BIGINT NOT NULL
);
CREATE TABLE engine_rate_limits (
    session_id TEXT NOT NULL PRIMARY KEY,
    status TEXT NOT NULL,
    kind TEXT NOT NULL,
    resets_at BIGINT NOT NULL,
    at BIGINT NOT NULL
);
CREATE INDEX events_turn_end ON events (session_id, at)
WHERE kind = 'session_changed' AND (orrery_internal.project_json(payload) #>> '{fields,state}') = 'done';
CREATE TABLE archived_rows (
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    archived_at BIGINT NOT NULL DEFAULT 0,
    unarchived_at BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (kind, id)
);
CREATE TABLE closure_verdicts (
    session_id TEXT PRIMARY KEY,
    changed BIGINT NOT NULL,
    closed BIGINT NOT NULL,
    why TEXT NOT NULL,
    at BIGINT NOT NULL
);
CREATE TABLE caller_events (
    event TEXT NOT NULL,
    session TEXT NOT NULL,
    at BIGINT NOT NULL,
    PRIMARY KEY (event, session)
);
CREATE TABLE cron_jobs (
    source_ordinal BIGINT NOT NULL UNIQUE DEFAULT orrery_internal.next_cursor('cron_jobs'),
    job_id TEXT PRIMARY KEY,
    session TEXT NOT NULL,
    tool_use_id TEXT NOT NULL,
    cron TEXT NOT NULL,
    prompt TEXT NOT NULL,
    recurring BIGINT NOT NULL,
    created_at BIGINT NOT NULL,
    last_fire_at BIGINT NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX cron_jobs_tool_use ON cron_jobs (session, tool_use_id);
CREATE INDEX cron_jobs_session ON cron_jobs (session);
CREATE TABLE prompt_states (
    seq BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('prompt_states'),
    session_id TEXT NOT NULL,
    write_id TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('queued', 'started', 'completed', 'canceled', 'discarded'))
);
CREATE INDEX prompt_states_write ON prompt_states (session_id, write_id, seq);
CREATE TABLE notice_history (
    id BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('notice_history'),
    pane TEXT NOT NULL DEFAULT '',
    session TEXT NOT NULL DEFAULT '',
    alert TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    block TEXT NOT NULL DEFAULT '',
    block_ref TEXT NOT NULL DEFAULT '',
    time BIGINT NOT NULL,
    read BOOLEAN NOT NULL DEFAULT FALSE,
    host TEXT NOT NULL DEFAULT '',
    account TEXT NOT NULL DEFAULT '',
    alert_id TEXT NOT NULL DEFAULT '',
    "user" TEXT NOT NULL DEFAULT '',
    quiet BOOLEAN NOT NULL DEFAULT FALSE,
    cleared BIGINT NOT NULL DEFAULT 0,
    cleared_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX notice_history_time ON notice_history (time);
CREATE TABLE pane_sends (
    id BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('pane_sends'),
    pane TEXT NOT NULL,
    text TEXT NOT NULL,
    client TEXT NOT NULL,
    at BIGINT NOT NULL,
    host TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT ''
);
CREATE TABLE llm_accounts (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    provider TEXT NOT NULL,
    plan TEXT NOT NULL DEFAULT '',
    token TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    created BIGINT NOT NULL,
    kind TEXT NOT NULL DEFAULT 'subscription' CHECK (kind IN ('subscription', 'billed')),
    seat TEXT NOT NULL DEFAULT '',
    group_id TEXT NOT NULL DEFAULT ''
);
CREATE TABLE route_registry (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    default_context TEXT NOT NULL
);
CREATE TABLE route_seats (
    id TEXT PRIMARY KEY,
    auth_mode TEXT NOT NULL CHECK (auth_mode IN ('forward', 'inject', 'sigv4')),
    upstream TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    api_key_env_file TEXT NOT NULL DEFAULT '',
    aws_profile TEXT NOT NULL DEFAULT '',
    aws_region TEXT NOT NULL DEFAULT '',
    model_map_env_file TEXT NOT NULL DEFAULT '',
    billing TEXT NOT NULL DEFAULT '',
    speed TEXT NOT NULL DEFAULT '',
    cache_ttl TEXT NOT NULL DEFAULT '',
    insecure BIGINT NOT NULL DEFAULT 0 CHECK (insecure IN (0, 1)),
    strip_cache_control BIGINT NOT NULL DEFAULT 0 CHECK (strip_cache_control IN (0, 1)),
    strict_structured_output BIGINT NOT NULL DEFAULT 0 CHECK (strict_structured_output IN (0, 1)),
    max_input_tokens BIGINT NOT NULL DEFAULT 0,
    strip_betas TEXT NOT NULL DEFAULT '[]'
);
CREATE TABLE route_contexts (
    id TEXT PRIMARY KEY,
    default_seat TEXT NOT NULL,
    has_subagents BIGINT NOT NULL DEFAULT 0 CHECK (has_subagents IN (0, 1)),
    subagent_default_seat TEXT NOT NULL DEFAULT ''
);
CREATE TABLE route_bindings (
    context TEXT NOT NULL,
    scope TEXT NOT NULL CHECK (scope IN ('model', 'subagent_agent_type', 'subagent_model')),
    selector TEXT NOT NULL,
    seat TEXT NOT NULL,
    PRIMARY KEY (context, scope, selector)
);
CREATE TABLE put_off_questions (
    kind TEXT NOT NULL,
    session_id TEXT NOT NULL,
    question TEXT NOT NULL,
    put_off_at BIGINT NOT NULL,
    host TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (kind, host, session_id, question)
);
CREATE INDEX notice_history_key ON notice_history (host, pane, session, alert, account, id);
CREATE TABLE account_groups (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    colour TEXT NOT NULL CHECK (colour IN ('blue', 'teal', 'green', 'lavender', 'maroon', 'rosewater')),
    position BIGINT NOT NULL
);
CREATE TABLE account_pins (
    dir TEXT PRIMARY KEY,
    account TEXT NOT NULL,
    created BIGINT NOT NULL
);
CREATE TABLE account_default (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    account TEXT NOT NULL
);
CREATE INDEX sessions_claude_session ON sessions (claude_session);
CREATE TABLE account_limit_answers (
    account TEXT NOT NULL,
    reset BIGINT NOT NULL,
    claim TEXT NOT NULL,
    choice TEXT NOT NULL,
    answered BIGINT NOT NULL,
    PRIMARY KEY (account, reset)
);
CREATE TABLE host_reports (
    host TEXT PRIMARY KEY,
    heard BIGINT NOT NULL,
    heartbeat BYTEA NOT NULL
);
CREATE TABLE host_health (
    id BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('host_health'),
    host TEXT NOT NULL,
    host_time BIGINT NOT NULL,
    received BIGINT NOT NULL,
    health BYTEA NOT NULL
);
CREATE INDEX host_health_host ON host_health (host, id);
CREATE INDEX host_health_received ON host_health (received);
CREATE TABLE host_inbox (
    id BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('host_inbox'),
    host TEXT NOT NULL,
    kind BIGINT NOT NULL,
    work BYTEA NOT NULL,
    queued BIGINT NOT NULL,
    taken BIGINT NULL,
    settled BIGINT NULL,
    result BYTEA NULL,
    follow TEXT NULL
);
CREATE INDEX host_inbox_host_id ON host_inbox (host, id);
CREATE INDEX host_inbox_settled ON host_inbox (settled);
CREATE INDEX host_inbox_follow ON host_inbox (host, follow);
CREATE INDEX pane_sends_host_pane_at ON pane_sends (host, pane, at);
CREATE TABLE users (
    login TEXT PRIMARY KEY,
    created BIGINT NOT NULL
);
CREATE TABLE devices (
    id TEXT PRIMARY KEY,
    "user" TEXT NOT NULL,
    kind TEXT NOT NULL,
    name TEXT NOT NULL,
    created BIGINT NOT NULL,
    last_seen BIGINT NOT NULL
);
CREATE TABLE device_inbox (
    id BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('device_inbox'),
    device TEXT NOT NULL,
    kind TEXT NOT NULL,
    item TEXT NOT NULL,
    queued BIGINT NOT NULL,
    settled BIGINT NULL
);
CREATE INDEX device_inbox_device_id ON device_inbox (device, id) WHERE settled IS NULL;
CREATE TABLE client_messages (
    source_ordinal BIGINT NOT NULL UNIQUE DEFAULT orrery_internal.next_cursor('client_messages'),
    id TEXT PRIMARY KEY,
    device TEXT NOT NULL,
    device_seq BIGINT NOT NULL,
    kind TEXT NOT NULL,
    target TEXT NOT NULL,
    body BYTEA NOT NULL,
    received BIGINT NOT NULL,
    state TEXT NOT NULL,
    state_at BIGINT NOT NULL,
    code TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    work BIGINT NULL,
    queued BIGINT NOT NULL DEFAULT 0,
    begun BIGINT NULL,
    told BIGINT NOT NULL DEFAULT 1,
    UNIQUE (device, device_seq)
);
CREATE TABLE alert_acks (
    alert TEXT NOT NULL,
    device TEXT NOT NULL,
    delivered BIGINT NULL,
    seen BIGINT NULL,
    PRIMARY KEY (alert, device)
);
CREATE TABLE alert_pushes (
    alert TEXT NOT NULL,
    device TEXT NOT NULL,
    endpoint TEXT NOT NULL,
    published BIGINT NOT NULL,
    accepted BIGINT NULL,
    PRIMARY KEY (alert, device, endpoint)
);
CREATE TABLE conversation_acks (
    device TEXT NOT NULL,
    conversation TEXT NOT NULL,
    transcript TEXT NOT NULL,
    seq BIGINT NOT NULL,
    at BIGINT NOT NULL,
    PRIMARY KEY (device, conversation, transcript)
);
CREATE INDEX host_inbox_unsettled ON host_inbox (host, id) WHERE settled IS NULL;
CREATE INDEX sessions_host_live ON sessions (host, server, id) WHERE kind = '';

CREATE VIEW session_usage_keys AS
SELECT id, kind, CAST(COALESCE(NULLIF(native_thread, ''), claude_session) AS TEXT) AS usage_key
FROM sessions;
CREATE INDEX sessions_usage_key ON sessions ((COALESCE(NULLIF(native_thread, ''), claude_session)));
CREATE TABLE usage_account_revision (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    revision BIGINT NOT NULL
);
CREATE INDEX host_inbox_host_kind_id ON host_inbox (host, kind, id);
CREATE INDEX host_inbox_host_kind_follow_untaken ON host_inbox (host, kind, follow)
    WHERE taken IS NULL AND settled IS NULL;
CREATE TABLE steps (
    id TEXT PRIMARY KEY,
    agent TEXT NOT NULL,
    prompt TEXT NOT NULL,
    output_schema TEXT NOT NULL,
    workspace TEXT NOT NULL,
    revision TEXT NOT NULL,
    worktree TEXT NOT NULL,
    done_value TEXT NOT NULL,
    read_only BOOLEAN NOT NULL,
    owned TEXT NOT NULL,
    started BIGINT NOT NULL,
    checks TEXT NOT NULL,
    result TEXT NOT NULL,
    status TEXT NOT NULL,
    end_value TEXT NOT NULL,
    reason TEXT NOT NULL,
    ended BIGINT NOT NULL,
    loop_round BIGINT NOT NULL DEFAULT 0,
    loop_owner_nudge TEXT NOT NULL DEFAULT '',
    loop_held BOOLEAN NOT NULL DEFAULT FALSE,
    loop_seq BIGINT NOT NULL DEFAULT 0,
    loop_limited BOOLEAN NOT NULL DEFAULT FALSE,
    loop_limit_kind TEXT NOT NULL DEFAULT '',
    loop_limit_resets BIGINT NOT NULL DEFAULT 0,
    checkout_head TEXT NOT NULL DEFAULT '',
    checkout_hash TEXT NOT NULL DEFAULT '',
    loop_stage TEXT NOT NULL DEFAULT '',
    loop_stage_from BIGINT NOT NULL DEFAULT 0,
    agents TEXT NOT NULL DEFAULT '',
    caller TEXT NOT NULL DEFAULT '',
    host TEXT NOT NULL DEFAULT '',
    purpose TEXT NOT NULL DEFAULT '',
    loop_failures TEXT NOT NULL DEFAULT '[]',
    fault TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL DEFAULT '',
    prompt_bytes BIGINT NOT NULL DEFAULT 0,
    prompt_sections TEXT NOT NULL DEFAULT '[]'
);
CREATE INDEX steps_open ON steps (id) WHERE end_value = '';
CREATE INDEX steps_unread ON steps (caller, ended, id) WHERE end_value <> '' AND caller <> '';
CREATE TABLE due_resumes (
    id TEXT PRIMARY KEY,
    target TEXT NOT NULL,
    resets BIGINT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('due', 'done')),
    probe BIGINT NOT NULL DEFAULT 0 CHECK (probe IN (0, 1)),
    since BIGINT NOT NULL DEFAULT 0,
    attempt BIGINT NOT NULL DEFAULT 0,
    blind BIGINT NOT NULL DEFAULT 0 CHECK (blind IN (0, 1)),
    chain BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX due_resumes_target ON due_resumes (target, resets);
CREATE INDEX due_resumes_due ON due_resumes (resets, id) WHERE state = 'due';
CREATE INDEX steps_by_caller ON steps (caller, started, id) WHERE caller <> '';
CREATE VIEW pending_steps AS
SELECT id, caller, started, ended, end_value
FROM steps
WHERE caller <> '' AND (end_value = '' OR NOT EXISTS (
    SELECT 1 FROM caller_events
    WHERE caller_events.event = 'step:' || steps.id AND caller_events.session = steps.caller
));
CREATE VIEW step_listings AS
SELECT
    steps.id,
    steps.agent,
    steps.workspace,
    steps.revision,
    steps.worktree,
    steps.read_only,
    steps.started,
    steps.checks,
    steps.status,
    steps.end_value,
    steps.reason,
    steps.ended,
    steps.purpose,
    steps.loop_limited,
    steps.loop_limit_kind,
    steps.loop_limit_resets,
    steps.loop_stage,
    steps.loop_stage_from,
    steps.caller,
    CASE WHEN steps.result IS JSON OBJECT THEN
        CASE WHEN json_typeof(orrery_internal.project_json(steps.result) -> 'summary') = 'string'
             THEN orrery_internal.project_json(steps.result) ->> 'summary' ELSE '' END
        ELSE '' END AS summary,
    steps.host
FROM steps;
CREATE VIEW step_session_listings AS
SELECT step_listings.*,
       CAST(COALESCE(sessions.harness, '') AS TEXT) AS harness,
       CAST(COALESCE(sessions.model, '') AS TEXT) AS model,
       CAST(COALESCE(sessions.placement_reason, '') AS TEXT) AS placement_reason
FROM step_listings LEFT JOIN placed_sessions sessions ON sessions.id = step_listings.id AND sessions.kind = 'step';
CREATE VIEW step_details AS
SELECT steps.*,
       CAST(COALESCE(sessions.harness, '') AS TEXT) AS harness,
       CAST(COALESCE(sessions.model, '') AS TEXT) AS model,
       CAST(COALESCE(sessions.placement_reason, '') AS TEXT) AS placement_reason
FROM steps LEFT JOIN placed_sessions sessions ON sessions.id = steps.id AND sessions.kind = 'step';
-- One row per Design. data is the controller's serialized protobuf state.
-- changes.sql guards the order of its versions and keeps a closed row closed.
CREATE TABLE deliveries (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    version BIGINT NOT NULL,
    data BYTEA NOT NULL,
    closed BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE TABLE delivery_history (
    design_id TEXT NOT NULL,
    version BIGINT NOT NULL,
    data BYTEA NOT NULL,
    PRIMARY KEY (design_id, version)
);
CREATE TABLE delivery_outputs (
    design_id TEXT NOT NULL,
    observation_id TEXT NOT NULL,
    body BYTEA NOT NULL,
    PRIMARY KEY (design_id, observation_id)
);
-- One row per record the whole fleet shares, such as its capacity ledger. A save
-- follows the version it read. Designs refer to it and never contain it.
CREATE TABLE scheduling_records (
    key TEXT PRIMARY KEY CHECK (key <> ''),
    version BIGINT NOT NULL CHECK (version > 0),
    data BYTEA NOT NULL
);
CREATE INDEX deliveries_open ON deliveries (id) WHERE NOT closed;
-- Fresh database seeds
INSERT INTO "pending_notice_ids" ("id", "high") VALUES (1,0);
INSERT INTO "usage_account_revision" ("id", "revision") VALUES (1,1);

CREATE FUNCTION orrery_internal.usage_llm_accounts_insert() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    UPDATE usage_account_revision SET revision = revision + 1 WHERE id = 1;
    RETURN NEW;
END
$$;
CREATE TRIGGER usage_llm_accounts_insert AFTER INSERT ON llm_accounts
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.usage_llm_accounts_insert();

CREATE FUNCTION orrery_internal.usage_llm_accounts_update() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF OLD.id IS DISTINCT FROM NEW.id OR OLD.name IS DISTINCT FROM NEW.name OR OLD.provider IS DISTINCT FROM NEW.provider
        OR OLD.kind IS DISTINCT FROM NEW.kind OR OLD.seat IS DISTINCT FROM NEW.seat THEN
        UPDATE usage_account_revision SET revision = revision + 1 WHERE id = 1;
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER usage_llm_accounts_update AFTER UPDATE ON llm_accounts
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.usage_llm_accounts_update();

CREATE FUNCTION orrery_internal.usage_llm_accounts_delete() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    UPDATE usage_account_revision SET revision = revision + 1 WHERE id = 1;
    RETURN OLD;
END
$$;
CREATE TRIGGER usage_llm_accounts_delete AFTER DELETE ON llm_accounts
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.usage_llm_accounts_delete();

CREATE FUNCTION orrery_internal.usage_account_default_insert() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF NEW.account != '' THEN
        UPDATE usage_account_revision SET revision = revision + 1 WHERE id = 1;
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER usage_account_default_insert AFTER INSERT ON account_default
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.usage_account_default_insert();

CREATE FUNCTION orrery_internal.usage_account_default_update() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF OLD.account != NEW.account THEN
        UPDATE usage_account_revision SET revision = revision + 1 WHERE id = 1;
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER usage_account_default_update AFTER UPDATE ON account_default
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.usage_account_default_update();

CREATE FUNCTION orrery_internal.usage_account_default_delete() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF OLD.account != '' THEN
        UPDATE usage_account_revision SET revision = revision + 1 WHERE id = 1;
    END IF;
    RETURN OLD;
END
$$;
CREATE TRIGGER usage_account_default_delete AFTER DELETE ON account_default
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.usage_account_default_delete();

CREATE TABLE goals (
    session_id TEXT PRIMARY KEY,
    version BIGINT NOT NULL,
    active BOOLEAN NOT NULL,
    data BYTEA NOT NULL
);
CREATE INDEX goals_active ON goals (session_id) WHERE active;

-- A project's schedules outlive the conversations that make and serve them.
-- due is the unix seconds of the next scheduled run, 0 when none is planned.
CREATE TABLE project_schedules (
    id TEXT PRIMARY KEY,
    project_host TEXT NOT NULL,
    project_dir TEXT NOT NULL,
    version BIGINT NOT NULL,
    created BIGINT NOT NULL,
    due BIGINT NOT NULL,
    runs BIGINT NOT NULL DEFAULT 0,
    data BYTEA NOT NULL
);
CREATE INDEX project_schedules_project ON project_schedules (project_host, project_dir, created DESC, id);
CREATE INDEX project_schedules_due ON project_schedules (due, id) WHERE due > 0;
-- Schedule data is UTF-8 encoded JSON. Index its status once on write so a
-- page read does not open every historical prompt to find the paused rows.
CREATE FUNCTION orrery_internal.schedule_ended(data BYTEA) RETURNS BOOLEAN
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
    SELECT COALESCE((orrery_internal.project_json(convert_from(data, 'UTF8')) ->> 'status')
        IN ('completed', 'cancelled'), false)
$$;
CREATE INDEX project_schedules_by_status ON project_schedules
    (orrery_internal.schedule_ended(data), created DESC, id);
CREATE INDEX project_schedules_project_status ON project_schedules
    (project_host, project_dir, orrery_internal.schedule_ended(data), created DESC, id);
CREATE TABLE project_schedule_runs (
    schedule_id TEXT NOT NULL,
    number BIGINT NOT NULL,
    session_id TEXT NOT NULL UNIQUE,
    due BIGINT NOT NULL,
    started BIGINT NOT NULL,
    missed BIGINT NOT NULL,
    host TEXT NOT NULL,
    dir TEXT NOT NULL,
    harness TEXT NOT NULL,
    model TEXT NOT NULL,
    PRIMARY KEY (schedule_id, number)
);
