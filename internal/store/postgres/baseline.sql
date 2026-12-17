-- PostgreSQL 18, SQLite controller schema version 256.
-- Run inside one transaction on an empty UTF-8 database with C collation.
-- The source disables foreign keys and prunes explicitly.
CREATE SCHEMA orrery_internal;
-- Written only by fresh provisioning or the offline importer.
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
    code TEXT NOT NULL DEFAULT '',
    colour TEXT NOT NULL DEFAULT '',
    symbol TEXT NOT NULL DEFAULT '',
    place TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    title_by_owner BOOLEAN NOT NULL DEFAULT FALSE,
    carried TEXT NOT NULL DEFAULT '[]',
    harness TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    effort TEXT NOT NULL DEFAULT '',
    native_thread TEXT NOT NULL DEFAULT ''
);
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
    gate TEXT NOT NULL,
    gate_limit BIGINT NOT NULL,
    started BIGINT NOT NULL,
    checks TEXT NOT NULL,
    result TEXT NOT NULL,
    status TEXT NOT NULL,
    end_value TEXT NOT NULL,
    reason TEXT NOT NULL,
    ended BIGINT NOT NULL,
    model_limit BIGINT NOT NULL DEFAULT 0,
    doing TEXT NOT NULL DEFAULT '',
    verdicts TEXT NOT NULL DEFAULT '[]',
    epic TEXT NOT NULL DEFAULT '',
    task TEXT NOT NULL DEFAULT '',
    gate_name TEXT NOT NULL DEFAULT '',
    gate_source TEXT NOT NULL DEFAULT '',
    gate_needs TEXT NOT NULL DEFAULT '[]',
    loop_round BIGINT NOT NULL DEFAULT 0,
    loop_nudge TEXT NOT NULL DEFAULT '',
    loop_owner_nudge TEXT NOT NULL DEFAULT '',
    loop_nudged BOOLEAN NOT NULL DEFAULT FALSE,
    loop_held BOOLEAN NOT NULL DEFAULT FALSE,
    loop_seq BIGINT NOT NULL DEFAULT 0,
    gate_grant TEXT NOT NULL DEFAULT '',
    gate_holder TEXT NOT NULL DEFAULT '',
    gate_round BIGINT NOT NULL DEFAULT 0,
    loop_limited BOOLEAN NOT NULL DEFAULT FALSE,
    loop_limit_kind TEXT NOT NULL DEFAULT '',
    loop_limit_resets BIGINT NOT NULL DEFAULT 0,
    loop_gate_from BIGINT NOT NULL DEFAULT 0,
    checkout_head TEXT NOT NULL DEFAULT '',
    checkout_hash TEXT NOT NULL DEFAULT '',
    loop_stage TEXT NOT NULL DEFAULT '',
    loop_stage_from BIGINT NOT NULL DEFAULT 0,
    agents TEXT NOT NULL DEFAULT '',
    unowned BIGINT NOT NULL DEFAULT 0,
    caller TEXT NOT NULL DEFAULT '',
    lines_counted BIGINT NOT NULL DEFAULT 0,
    lines_files BIGINT NOT NULL DEFAULT 0,
    lines_added BIGINT NOT NULL DEFAULT 0,
    lines_removed BIGINT NOT NULL DEFAULT 0,
    host TEXT NOT NULL DEFAULT '',
    purpose TEXT NOT NULL DEFAULT '',
    loop_failures TEXT NOT NULL DEFAULT '[]',
    loop_judged TEXT NOT NULL DEFAULT '[]',
    unjudged BIGINT NOT NULL DEFAULT 0,
    fault TEXT NOT NULL DEFAULT '',
    triage_gate BIGINT NOT NULL DEFAULT 0,
    loop_escalated TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL DEFAULT '',
    prompt_bytes BIGINT NOT NULL DEFAULT 0,
    prompt_sections TEXT NOT NULL DEFAULT '[]',
    scratch BOOLEAN NOT NULL DEFAULT FALSE CHECK (NOT scratch OR read_only)
);
CREATE TABLE grants (
    id TEXT PRIMARY KEY,
    project TEXT NOT NULL,
    client_pid BIGINT NOT NULL,
    client_start BIGINT NOT NULL,
    pools TEXT NOT NULL,
    granted BIGINT NOT NULL,
    command TEXT NOT NULL DEFAULT '[]',
    holder TEXT NOT NULL DEFAULT '',
    host TEXT NOT NULL DEFAULT '',
    client_host TEXT,
    kind TEXT,
    expectation TEXT
);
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
    epic TEXT NOT NULL DEFAULT '',
    host TEXT NOT NULL DEFAULT '',
    design TEXT NOT NULL DEFAULT '',
    design_epic TEXT NOT NULL DEFAULT '',
    design_contract TEXT NOT NULL DEFAULT '',
    design_question TEXT NOT NULL DEFAULT '',
    design_step TEXT NOT NULL DEFAULT '',
    alert_id TEXT NOT NULL DEFAULT ''
);
CREATE TABLE pending_notice_ids (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    high BIGINT NOT NULL
);
CREATE TABLE epics (
    id TEXT PRIMARY KEY,
    repository TEXT NOT NULL,
    title TEXT NOT NULL,
    approved TEXT NOT NULL,
    intent TEXT NOT NULL,
    care TEXT NOT NULL,
    approach TEXT NOT NULL,
    release_then TEXT NOT NULL,
    checks TEXT NOT NULL,
    phase TEXT NOT NULL,
    created BIGINT NOT NULL,
    changed BIGINT NOT NULL,
    paused BIGINT NOT NULL DEFAULT 0,
    parked TEXT NOT NULL DEFAULT '',
    retried BIGINT NOT NULL DEFAULT 0,
    base TEXT NOT NULL DEFAULT '',
    branch TEXT NOT NULL DEFAULT '' CHECK (branch IN ('', 'creating', 'created')),
    workflow TEXT NOT NULL DEFAULT '',
    workflow_text TEXT NOT NULL DEFAULT '', workflow_sha256 TEXT NOT NULL DEFAULT '',
    pause_source TEXT NOT NULL DEFAULT '' CHECK (pause_source IN ('', 'owner', 'limit')),
    stored_base TEXT NOT NULL DEFAULT '',
    candidate TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    phase_at BIGINT NOT NULL DEFAULT 0,
    report_phase TEXT NOT NULL DEFAULT '',
    report_shipped TEXT NOT NULL DEFAULT '[]',
    report_not_shipped TEXT NOT NULL DEFAULT '[]',
    report_why TEXT NOT NULL DEFAULT '',
    closed_by TEXT NOT NULL DEFAULT '',
    superseded_by TEXT NOT NULL DEFAULT '',
    park_class TEXT NOT NULL DEFAULT '',
    steerer TEXT NOT NULL DEFAULT '',
    host TEXT NOT NULL DEFAULT '',
    release_tag TEXT NOT NULL DEFAULT '',
    number BIGINT NOT NULL DEFAULT 0,
    colour_index BIGINT NOT NULL DEFAULT 0,
    short_title TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    sigil TEXT NOT NULL DEFAULT '',
    landing BIGINT NOT NULL DEFAULT 0
);
CREATE TABLE epic_failures (
    epic TEXT NOT NULL,
    position BIGINT NOT NULL,
    id TEXT NOT NULL,
    text TEXT NOT NULL,
    rating TEXT NOT NULL,
    response TEXT NOT NULL,
    verb TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, position)
);
CREATE TABLE epic_additions (
    epic TEXT NOT NULL,
    position BIGINT NOT NULL,
    location TEXT NOT NULL,
    what TEXT NOT NULL,
    why TEXT NOT NULL,
    cost TEXT NOT NULL,
    PRIMARY KEY (epic, position)
);
CREATE TABLE epic_requirements (
    epic TEXT NOT NULL,
    position BIGINT NOT NULL,
    id TEXT NOT NULL,
    text TEXT NOT NULL,
    evidence TEXT NOT NULL,
    kind TEXT NOT NULL,
    item TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, position)
);
CREATE TABLE epic_premises (
    epic TEXT NOT NULL,
    position BIGINT NOT NULL,
    id TEXT NOT NULL,
    text TEXT NOT NULL,
    if_wrong TEXT NOT NULL,
    survives BIGINT,
    PRIMARY KEY (epic, position)
);
CREATE TABLE epic_exclusions (
    epic TEXT NOT NULL,
    position BIGINT NOT NULL,
    text TEXT NOT NULL,
    PRIMARY KEY (epic, position)
);
CREATE TABLE epic_alternatives (
    epic TEXT NOT NULL,
    position BIGINT NOT NULL,
    alternative TEXT NOT NULL,
    why_not TEXT NOT NULL,
    reconsider TEXT NOT NULL,
    PRIMARY KEY (epic, position)
);
CREATE TABLE epic_release_steps (
    epic TEXT NOT NULL,
    position BIGINT NOT NULL,
    step TEXT NOT NULL,
    target TEXT NOT NULL,
    undo TEXT NOT NULL,
    kind TEXT NOT NULL DEFAULT '',
    params TEXT NOT NULL DEFAULT '{}',
    source TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, position)
);
CREATE TABLE epic_decisions (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    client_id TEXT NOT NULL,
    text TEXT NOT NULL,
    time BIGINT NOT NULL,
    question BIGINT NOT NULL DEFAULT 0,
    maker TEXT NOT NULL DEFAULT '',
    maker_session TEXT NOT NULL DEFAULT '',
    recipient TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, seq),
    UNIQUE (epic, client_id)
);

CREATE TABLE epic_triggers (
    epic TEXT NOT NULL,
    id TEXT NOT NULL,
    cause TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('pending', 'claimed', 'consumed')),
    turn BIGINT NOT NULL DEFAULT 0,
    created BIGINT NOT NULL,
    PRIMARY KEY (epic, id)
);
CREATE TABLE epic_turns (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    step TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN ('running', 'succeeded', 'failed', 'free')),
    reason TEXT NOT NULL DEFAULT '',
    seen BIGINT NOT NULL,
    outline TEXT NOT NULL DEFAULT '',
    outcome TEXT NOT NULL DEFAULT '',
    started BIGINT NOT NULL,
    ended BIGINT NOT NULL DEFAULT 0,
    told BIGINT NOT NULL DEFAULT 0,
    stop BIGINT NOT NULL DEFAULT 0,
    resets BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (epic, seq)
);
CREATE UNIQUE INDEX epic_turns_one_running ON epic_turns (epic) WHERE state = 'running';
CREATE TABLE epic_turn_decisions (
    epic TEXT NOT NULL,
    turn BIGINT NOT NULL,
    position BIGINT NOT NULL,
    text TEXT NOT NULL,
    PRIMARY KEY (epic, turn, position)
);
CREATE TABLE epic_task_files (
    epic TEXT NOT NULL,
    task BIGINT NOT NULL,
    position BIGINT NOT NULL,
    path TEXT NOT NULL,
    PRIMARY KEY (epic, task, position)
);
CREATE TABLE epic_task_requirements (
    epic TEXT NOT NULL,
    task BIGINT NOT NULL,
    position BIGINT NOT NULL,
    requirement TEXT NOT NULL,
    PRIMARY KEY (epic, task, position)
);
CREATE TABLE epic_questions (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    turn BIGINT NOT NULL,
    text TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'open',
    label TEXT NOT NULL DEFAULT '',
    choices TEXT NOT NULL DEFAULT '[]',
    recommended TEXT NOT NULL DEFAULT '',
    why TEXT NOT NULL DEFAULT '',
    confidence TEXT NOT NULL DEFAULT '',
    replaces BIGINT NOT NULL DEFAULT 0,
    replaced_by BIGINT NOT NULL DEFAULT 0,
    choice TEXT NOT NULL DEFAULT '',
    escalated BIGINT NOT NULL DEFAULT 0,
    escalation_reason TEXT NOT NULL DEFAULT '',
    escalation_maker TEXT NOT NULL DEFAULT '',
    escalation_session TEXT NOT NULL DEFAULT '',
    escalation_told BIGINT NOT NULL DEFAULT 0,
    offers_other BIGINT NOT NULL DEFAULT 1,
    difference TEXT NOT NULL DEFAULT '',
    need_key TEXT NOT NULL DEFAULT '',
    reversibility TEXT NOT NULL DEFAULT '[]',
    PRIMARY KEY (epic, seq)
);
CREATE TABLE engine_rate_limits (
    session_id TEXT NOT NULL PRIMARY KEY,
    status TEXT NOT NULL,
    kind TEXT NOT NULL,
    resets_at BIGINT NOT NULL,
    at BIGINT NOT NULL
);
CREATE TABLE pushed_epic_notices (
    epic TEXT PRIMARY KEY,
    time BIGINT NOT NULL
);
CREATE TABLE epic_gates (
    epic TEXT NOT NULL,
    position BIGINT NOT NULL,
    name TEXT NOT NULL,
    argv TEXT NOT NULL,
    limit_seconds BIGINT NOT NULL,
    needs TEXT NOT NULL,
    agent TEXT NOT NULL,
    must TEXT NOT NULL,
    must_not TEXT NOT NULL,
    always BIGINT NOT NULL DEFAULT 0 CHECK (always IN (0, 1)),
    note TEXT NOT NULL DEFAULT '',
    cores DOUBLE PRECISION NOT NULL DEFAULT 0,
    memory TEXT NOT NULL DEFAULT '',
    gpu DOUBLE PRECISION NOT NULL DEFAULT 0,
    vram TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, position)
);
CREATE TABLE epic_gate_lists (
    epic TEXT NOT NULL,
    list TEXT NOT NULL CHECK (list IN ('done', 'review')),
    position BIGINT NOT NULL,
    gate TEXT NOT NULL,
    PRIMARY KEY (epic, list, position)
);
CREATE TABLE evidence_artifacts (
    run TEXT NOT NULL,
    position BIGINT NOT NULL,
    path TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('kept', 'missing', 'over_cap')),
    hash TEXT NOT NULL DEFAULT '',
    blob TEXT NOT NULL DEFAULT '',
    size BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (run, position)
);
CREATE TABLE epic_tells (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    text TEXT NOT NULL,
    at BIGINT NOT NULL,
    told BIGINT NOT NULL DEFAULT 0,
    question BIGINT NOT NULL DEFAULT 0,
    steerer_delivered BIGINT NOT NULL DEFAULT 0,
    audience TEXT NOT NULL DEFAULT 'owner' CHECK (audience IN ('owner', 'steerer', 'none')),
    PRIMARY KEY (epic, seq)
);
CREATE TABLE epic_workflow_nodes (
    epic TEXT NOT NULL,
    position BIGINT NOT NULL,
    id TEXT NOT NULL,
    parent TEXT NOT NULL,
    kind TEXT NOT NULL,
    PRIMARY KEY (epic, position)
);
CREATE INDEX events_turn_end ON events (session_id, at)
WHERE kind = 'session_changed' AND (orrery_internal.project_json(payload) #>> '{fields,state}') = 'done';
CREATE TABLE due_resumes (
    id TEXT PRIMARY KEY,
    kind TEXT NOT NULL CHECK (kind IN ('step', 'epic')),
    target TEXT NOT NULL,
    resets BIGINT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('due', 'done')),
    probe BIGINT NOT NULL DEFAULT 0 CHECK (probe IN (0, 1)),
    since BIGINT NOT NULL DEFAULT 0,
    attempt BIGINT NOT NULL DEFAULT 0,
    blind BIGINT NOT NULL DEFAULT 0 CHECK (blind IN (0, 1)),
    stuck BIGINT NOT NULL DEFAULT 0 CHECK (stuck IN (0, 1)),
    told BIGINT NOT NULL DEFAULT 0 CHECK (told IN (0, 1)),
    account TEXT NOT NULL DEFAULT '',
    chain BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX due_resumes_target ON due_resumes (kind, target, resets);
CREATE INDEX due_resumes_due ON due_resumes (resets, id) WHERE state = 'due';
CREATE TABLE epic_node_runs (
    source_ordinal BIGINT NOT NULL UNIQUE DEFAULT orrery_internal.next_cursor('epic_node_runs'),
    epic TEXT NOT NULL,
    path TEXT NOT NULL,
    id TEXT NOT NULL,
    node TEXT NOT NULL,
    kind TEXT NOT NULL,
    task BIGINT NOT NULL DEFAULT 0,
    round BIGINT NOT NULL DEFAULT 0,
    state TEXT NOT NULL,
    outcome TEXT NOT NULL DEFAULT '',
    loop_round BIGINT NOT NULL DEFAULT 0,
    granted BIGINT NOT NULL DEFAULT 0,
    mark BIGINT NOT NULL DEFAULT 0,
    started BIGINT NOT NULL DEFAULT 0,
    ended BIGINT NOT NULL DEFAULT 0,
    attempt BIGINT NOT NULL DEFAULT 0,
    revision TEXT NOT NULL DEFAULT '',
    refs TEXT NOT NULL DEFAULT '',
    refs_checked BIGINT NOT NULL DEFAULT 0,
    result TEXT NOT NULL DEFAULT '',
    output TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, path)
);
CREATE UNIQUE INDEX epic_node_runs_id ON epic_node_runs (epic, id);
CREATE TABLE epic_node_checks (
    source_ordinal BIGINT NOT NULL UNIQUE DEFAULT orrery_internal.next_cursor('epic_node_checks'),
    id TEXT PRIMARY KEY,
    epic TEXT NOT NULL,
    path TEXT NOT NULL,
    revision TEXT NOT NULL,
    argv TEXT NOT NULL,
    limit_seconds BIGINT NOT NULL,
    needs TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('running', 'ended')),
    grant_id TEXT NOT NULL DEFAULT '',
    holder TEXT NOT NULL DEFAULT '',
    exit BIGINT NOT NULL DEFAULT 0,
    timed_out BIGINT NOT NULL DEFAULT 0,
    not_run TEXT NOT NULL DEFAULT '',
    stdout TEXT NOT NULL DEFAULT '',
    stderr TEXT NOT NULL DEFAULT '',
    created BIGINT NOT NULL,
    ended BIGINT NOT NULL DEFAULT 0,
    key_lines TEXT NOT NULL DEFAULT '[]',
    on_controller BIGINT NOT NULL DEFAULT 0,
    step TEXT NOT NULL DEFAULT '',
    cpu_usec BIGINT,
    peak_bytes BIGINT,
    gate TEXT NOT NULL DEFAULT '',
    module TEXT NOT NULL DEFAULT '',
    build TEXT NOT NULL DEFAULT '',
    stopped TEXT NOT NULL DEFAULT '',
    sample TEXT NOT NULL DEFAULT '',
    sample_key TEXT NOT NULL DEFAULT '',
    sample_note TEXT NOT NULL DEFAULT ''
);
CREATE INDEX epic_node_checks_epic_created ON epic_node_checks (epic, created);
CREATE TABLE pushed_alert_notices (
    alert TEXT PRIMARY KEY,
    time BIGINT NOT NULL
);
CREATE TABLE epic_reviewers (
    epic TEXT NOT NULL,
    position BIGINT NOT NULL,
    name TEXT NOT NULL,
    enabled BIGINT NOT NULL,
    stage TEXT NOT NULL,
    must TEXT NOT NULL,
    must_not TEXT NOT NULL,
    prompt TEXT NOT NULL,
    agent TEXT NOT NULL,
    model TEXT NOT NULL,
    tools TEXT NOT NULL,
    effort TEXT NOT NULL,
    limit_seconds BIGINT NOT NULL,
    verify BIGINT NOT NULL,
    gate_output BIGINT NOT NULL DEFAULT 0,
    harness TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, position),
    UNIQUE (epic, name)
);
CREATE TABLE epic_reviews (
    epic TEXT PRIMARY KEY,
    frozen TEXT NOT NULL,
    clean TEXT NOT NULL DEFAULT ''
);
CREATE TABLE epic_review_verdicts (
    epic TEXT NOT NULL,
    position BIGINT NOT NULL,
    reviewer TEXT NOT NULL,
    step TEXT NOT NULL,
    verdict TEXT NOT NULL,
    reason TEXT NOT NULL,
    PRIMARY KEY (epic, position)
);
CREATE TABLE epic_ledger (
    epic TEXT NOT NULL,
    id TEXT NOT NULL,
    position BIGINT NOT NULL,
    reviewer TEXT NOT NULL,
    finding TEXT NOT NULL,
    claim TEXT NOT NULL,
    citation TEXT NOT NULL,
    location TEXT NOT NULL,
    evidence TEXT NOT NULL,
    verify_by TEXT NOT NULL,
    step TEXT NOT NULL,
    result TEXT NOT NULL,
    unverified BIGINT NOT NULL,
    reason TEXT NOT NULL,
    PRIMARY KEY (epic, id)
);
CREATE TABLE epic_review_rounds (
    epic TEXT NOT NULL,
    round BIGINT NOT NULL,
    revision TEXT NOT NULL,
    tasks TEXT NOT NULL,
    outcome TEXT NOT NULL,
    PRIMARY KEY (epic, round)
);
CREATE TABLE epic_closures (
    epic TEXT NOT NULL,
    round BIGINT NOT NULL,
    finding TEXT NOT NULL,
    step TEXT NOT NULL,
    result TEXT NOT NULL,
    reason TEXT NOT NULL,
    PRIMARY KEY (epic, round, finding)
);
CREATE TABLE epic_review_holds (
    epic TEXT NOT NULL,
    step TEXT NOT NULL,
    PRIMARY KEY (epic, step)
);
CREATE TABLE epic_task_contributes (
    epic TEXT NOT NULL,
    task BIGINT NOT NULL,
    position BIGINT NOT NULL,
    requirement TEXT NOT NULL,
    PRIMARY KEY (epic, task, position)
);
CREATE TABLE epic_release_runs (
    epic TEXT NOT NULL,
    part TEXT NOT NULL,
    position BIGINT NOT NULL,
    attempt BIGINT NOT NULL,
    step TEXT NOT NULL,
    start TEXT NOT NULL,
    head TEXT NOT NULL,
    finish TEXT NOT NULL,
    commits TEXT NOT NULL,
    evidence TEXT NOT NULL,
    passed BOOLEAN NOT NULL,
    reason TEXT NOT NULL,
    at BIGINT NOT NULL,
    PRIMARY KEY (epic, part, position, attempt)
);
CREATE TABLE epic_task_test_changes (
    epic TEXT NOT NULL,
    task BIGINT NOT NULL,
    position BIGINT NOT NULL,
    path TEXT NOT NULL,
    PRIMARY KEY (epic, task, position)
);
CREATE TABLE epic_sessions (
    epic TEXT NOT NULL,
    session TEXT NOT NULL,
    call TEXT NOT NULL,
    at BIGINT NOT NULL,
    creator BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (epic, session)
);
CREATE TABLE epic_seen (
    epic TEXT NOT NULL PRIMARY KEY,
    at BIGINT NOT NULL
);
CREATE TABLE planner_actions (
    epic TEXT NOT NULL,
    turn BIGINT NOT NULL,
    position BIGINT NOT NULL,
    kind TEXT NOT NULL,
    node TEXT NOT NULL DEFAULT '',
    task BIGINT NOT NULL DEFAULT 0,
    close_kind TEXT NOT NULL DEFAULT '',
    by_epic TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('pending', 'taken', 'refused')),
    refusal TEXT NOT NULL DEFAULT '',
    park BIGINT NOT NULL DEFAULT 0,
    requirement TEXT NOT NULL DEFAULT '',
    item TEXT NOT NULL DEFAULT '',
    deliverable TEXT NOT NULL DEFAULT '',
    files TEXT NOT NULL DEFAULT '[]',
    remove_files TEXT NOT NULL DEFAULT '[]',
    reviewer TEXT NOT NULL DEFAULT '',
    split_tasks TEXT NOT NULL DEFAULT '[]',
    PRIMARY KEY (epic, turn, position)
);
CREATE INDEX planner_actions_state ON planner_actions (state, epic, turn, position);
CREATE TABLE epic_parks (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    class TEXT NOT NULL,
    subject TEXT NOT NULL,
    chain BIGINT NOT NULL,
    reason TEXT NOT NULL,
    created BIGINT NOT NULL,
    stored_base TEXT NOT NULL DEFAULT '',
    candidate TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL DEFAULT 'planner' CHECK (state IN ('planner', 'owner')),
    PRIMARY KEY (epic, seq)
);
CREATE TABLE archived_rows (
    kind TEXT NOT NULL,
    id TEXT NOT NULL,
    archived_at BIGINT NOT NULL DEFAULT 0,
    unarchived_at BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (kind, id)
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
CREATE INDEX steps_epic_task ON steps (epic, task, started, id);
CREATE INDEX steps_open ON steps (id) WHERE end_value = '';
CREATE INDEX steps_unread ON steps (caller, ended, id) WHERE end_value <> '' AND caller <> '';
CREATE TABLE epic_park_question_runs (
    epic TEXT NOT NULL,
    question BIGINT NOT NULL,
    path TEXT NOT NULL,
    PRIMARY KEY (epic, question)
);
CREATE TABLE epic_revisions (
    epic TEXT PRIMARY KEY,
    revision BIGINT NOT NULL
);
CREATE TABLE epic_task_refused (
    epic TEXT NOT NULL,
    task BIGINT NOT NULL,
    path TEXT NOT NULL,
    decision TEXT NOT NULL,
    created BIGINT NOT NULL,
    PRIMARY KEY (epic, task, path)
);
CREATE TABLE notice_history (
    id BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('notice_history'),
    pane TEXT NOT NULL DEFAULT '',
    session TEXT NOT NULL DEFAULT '',
    epic TEXT NOT NULL DEFAULT '',
    alert TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    block TEXT NOT NULL DEFAULT '',
    block_ref TEXT NOT NULL DEFAULT '',
    time BIGINT NOT NULL,
    read BOOLEAN NOT NULL DEFAULT FALSE,
    host TEXT NOT NULL DEFAULT '',
    design TEXT NOT NULL DEFAULT '',
    design_epic TEXT NOT NULL DEFAULT '',
    design_contract TEXT NOT NULL DEFAULT '',
    design_question TEXT NOT NULL DEFAULT '',
    design_step TEXT NOT NULL DEFAULT '',
    message BIGINT NOT NULL DEFAULT 0,
    account TEXT NOT NULL DEFAULT '',
    alert_id TEXT NOT NULL DEFAULT '',
    "user" TEXT NOT NULL DEFAULT '',
    quiet BOOLEAN NOT NULL DEFAULT FALSE,
    cleared BIGINT NOT NULL DEFAULT 0,
    cleared_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX notice_history_time ON notice_history (time);
CREATE TABLE planner_unresolvable (
    epic TEXT NOT NULL,
    turn BIGINT NOT NULL,
    position BIGINT NOT NULL,
    gap TEXT NOT NULL,
    reason TEXT NOT NULL,
    recommended TEXT NOT NULL CHECK (recommended IN ('release', 'correct')),
    PRIMARY KEY (epic, turn, position)
);
CREATE TABLE epic_gap_turns (
    epic TEXT NOT NULL,
    gap TEXT NOT NULL,
    turn BIGINT NOT NULL,
    reason TEXT NOT NULL,
    created BIGINT NOT NULL,
    base TEXT NOT NULL DEFAULT '',
    signature TEXT NOT NULL DEFAULT '',
    tasks BIGINT NOT NULL DEFAULT 0,
    runs BIGINT NOT NULL DEFAULT 0,
    actions BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (epic, gap, turn)
);
CREATE TABLE epic_review_reruns (
    epic TEXT NOT NULL,
    reviewer TEXT NOT NULL,
    turn BIGINT NOT NULL,
    position BIGINT NOT NULL,
    created BIGINT NOT NULL,
    PRIMARY KEY (epic, turn, position)
);
CREATE TABLE epic_actions (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    kind TEXT NOT NULL,
    maker TEXT NOT NULL,
    maker_session TEXT NOT NULL DEFAULT '',
    from_session TEXT NOT NULL DEFAULT '',
    to_session TEXT NOT NULL DEFAULT '',
    recipient TEXT NOT NULL DEFAULT '',
    at BIGINT NOT NULL,
    PRIMARY KEY (epic, seq)
);
CREATE TABLE contracts (
    id TEXT PRIMARY KEY,
    created BIGINT NOT NULL,
    staged BIGINT NOT NULL DEFAULT 0
);
CREATE TABLE contract_versions (
    contract TEXT NOT NULL,
    version BIGINT NOT NULL,
    repository TEXT NOT NULL,
    title TEXT NOT NULL,
    care TEXT NOT NULL,
    body TEXT NOT NULL,            -- the EpicContract in protobuf JSON, as enginehost wrote it
    decisions TEXT NOT NULL,       -- JSON array of store.ContractDecision
    open_decisions BIGINT NOT NULL,
    words TEXT NOT NULL,
    writer TEXT NOT NULL,          -- a sessions row id; no reference to sessions
    at BIGINT NOT NULL,
    changed_rows TEXT NOT NULL,    -- JSON array of strings
    changed_sections TEXT NOT NULL,-- JSON array of strings
    PRIMARY KEY (contract, version)
);
CREATE TABLE epic_amendments (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    requirement TEXT NOT NULL,
    amender TEXT NOT NULL CHECK (amender IN ('owner', 'planner', 'conversation', 'orreryd')),
    turn BIGINT NOT NULL DEFAULT 0,
    position BIGINT NOT NULL DEFAULT 0,
    prior_item TEXT NOT NULL,
    item TEXT NOT NULL,
    reason TEXT NOT NULL,
    base TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('checking', 'capturing', 'applied', 'refused')),
    red_attempt BIGINT NOT NULL DEFAULT 0,
    red_run TEXT NOT NULL,
    stored_base TEXT NOT NULL DEFAULT '',
    green_attempt BIGINT NOT NULL DEFAULT 0,
    green_run TEXT NOT NULL DEFAULT '',
    repro_check TEXT NOT NULL DEFAULT '',
    refusal TEXT NOT NULL DEFAULT '',
    created BIGINT NOT NULL,
    settled BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (epic, seq)
);
CREATE INDEX epic_amendments_state ON epic_amendments (state, epic, seq);
CREATE TABLE epic_task_reviews (
    epic TEXT NOT NULL,
    task BIGINT NOT NULL,
    generation BIGINT NOT NULL,
    attempt BIGINT NOT NULL,
    position BIGINT NOT NULL,
    gate TEXT NOT NULL,
    step TEXT NOT NULL,
    verdict TEXT NOT NULL CHECK (verdict IN ('holds', 'fails', 'undetermined')),
    reason TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, task, generation, attempt, position)
);
CREATE TABLE epic_task_findings (
    epic TEXT NOT NULL,
    task BIGINT NOT NULL,
    generation BIGINT NOT NULL,
    attempt BIGINT NOT NULL,
    review BIGINT NOT NULL,
    position BIGINT NOT NULL,
    id TEXT NOT NULL,
    claim TEXT NOT NULL,
    citation TEXT NOT NULL,
    location TEXT NOT NULL,
    evidence TEXT NOT NULL,
    verify_by TEXT NOT NULL,
    step TEXT NOT NULL DEFAULT '',
    result TEXT NOT NULL DEFAULT '' CHECK (result IN ('', 'confirmed', 'dropped', 'undecided')),
    reason TEXT NOT NULL DEFAULT '',
    unverified BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (epic, task, generation, attempt, review, position)
);
CREATE TABLE epic_task_rung_outcomes (
    epic TEXT NOT NULL,
    task BIGINT NOT NULL,
    generation BIGINT NOT NULL,
    rung BIGINT NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('failed', 'accepted', 'gap')),
    reason TEXT NOT NULL DEFAULT '',
    ended BIGINT NOT NULL,
    tree TEXT NOT NULL DEFAULT '',
    signature TEXT NOT NULL DEFAULT '',
    moved_by TEXT NOT NULL DEFAULT '',
    gate TEXT NOT NULL DEFAULT '',
    assertion TEXT NOT NULL DEFAULT '',
    step TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, task, generation, rung)
);
CREATE TABLE epic_task_rungs (
    epic TEXT NOT NULL,
    task BIGINT NOT NULL,
    generation BIGINT NOT NULL,
    rung BIGINT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('attempt', 'rescue', 'orchestrator', 'approach', 'gap')),
    moved_by TEXT NOT NULL DEFAULT ''
        CHECK (moved_by IN ('', 'unit', 'finding', 'fail_decision', 'cannot_meet', 'fail_task', 'send_back',
            'dependency')),
    cause TEXT NOT NULL DEFAULT '',
    gate TEXT NOT NULL DEFAULT '',
    assertion TEXT NOT NULL DEFAULT '',
    step TEXT NOT NULL DEFAULT '',
    created BIGINT NOT NULL,
    PRIMARY KEY (epic, task, generation, rung)
);
CREATE TABLE pane_sends (
    id BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('pane_sends'),
    pane TEXT NOT NULL,
    text TEXT NOT NULL,
    client TEXT NOT NULL,
    at BIGINT NOT NULL,
    host TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT ''
);
CREATE TABLE closure_verdicts (
    session_id TEXT PRIMARY KEY,
    changed BIGINT NOT NULL,
    closed BIGINT NOT NULL,
    why TEXT NOT NULL,
    at BIGINT NOT NULL
);
CREATE TABLE epic_tasks (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    turn BIGINT NOT NULL,
    title TEXT NOT NULL,
    deliverable TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'open',
    gate TEXT NOT NULL DEFAULT '',
    evidence TEXT NOT NULL DEFAULT '',
    stage TEXT NOT NULL DEFAULT ''
        CHECK (stage IN ('', 'red', 'implement', 'orchestrate', 'green', 'review', 'verify', 'design')),
    base TEXT NOT NULL DEFAULT '',
    attempt BIGINT NOT NULL DEFAULT 0,
    rerun BIGINT NOT NULL DEFAULT 0,
    held TEXT NOT NULL DEFAULT '' CHECK (held IN ('', 'stopped', 'parked', 'waiting', 'asked')),
    step TEXT NOT NULL DEFAULT '',
    red_run TEXT NOT NULL DEFAULT '',
    green_run TEXT NOT NULL DEFAULT '',
    revision TEXT NOT NULL DEFAULT '',
    failure TEXT NOT NULL DEFAULT '',
    review TEXT NOT NULL DEFAULT '' CHECK (review IN ('', 'unreviewed', 'reviewed')),
    refs TEXT NOT NULL DEFAULT '',
    gate_pos BIGINT NOT NULL DEFAULT 0,
    finding_pos BIGINT NOT NULL DEFAULT 0,
    batch TEXT NOT NULL DEFAULT '',
    guard TEXT NOT NULL DEFAULT '',
    needs_files TEXT NOT NULL DEFAULT '[]',
    decisions BIGINT NOT NULL DEFAULT 0,
    after_tasks TEXT NOT NULL DEFAULT '',
    question BIGINT NOT NULL DEFAULT 0,
    gate_changes TEXT NOT NULL DEFAULT '[]',
    decided TEXT NOT NULL DEFAULT '',
    notes TEXT NOT NULL DEFAULT '[]',
    generation BIGINT NOT NULL DEFAULT 0,
    depends_on TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT '' CHECK (kind IN ('', 'design')),
    revises BIGINT NOT NULL DEFAULT 0,
    split_from BIGINT NOT NULL DEFAULT 0,
    no_verdicts TEXT NOT NULL DEFAULT '',
    fault TEXT NOT NULL DEFAULT '',
    park_class TEXT NOT NULL DEFAULT '',
    park TEXT NOT NULL DEFAULT '',
    park_wake TEXT NOT NULL DEFAULT '',
    declared_files TEXT NOT NULL DEFAULT '[]',
    writer TEXT NOT NULL DEFAULT '',
    writer_reason TEXT NOT NULL DEFAULT '',
    additional_evidence TEXT NOT NULL DEFAULT '[]',
    proof_pos BIGINT NOT NULL DEFAULT 0,
    proof_runs TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, seq)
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
CREATE TABLE integrate_rounds (
    epic TEXT NOT NULL,
    path TEXT NOT NULL,
    attempt BIGINT NOT NULL,
    task BIGINT NOT NULL,
    round BIGINT NOT NULL,
    step TEXT NOT NULL,
    verdict TEXT NOT NULL CHECK (verdict IN ('merged', 'clash', 'ended', 'blocked')),
    head TEXT NOT NULL DEFAULT '',
    explanation TEXT NOT NULL DEFAULT '',
    outcome TEXT NOT NULL DEFAULT '' CHECK (outcome IN ('', 'composed', 'failed', 'passed', 'skipped')),
    failure TEXT NOT NULL DEFAULT '',
    created BIGINT NOT NULL,
    signature TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, path, attempt, task, round)
);
CREATE TABLE designs (
    id TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    conversation TEXT NOT NULL,    -- a sessions row id; no reference to sessions
    created BIGINT NOT NULL,
    host TEXT NOT NULL DEFAULT '',
    idea TEXT NOT NULL DEFAULT '',
    idea_messages TEXT NOT NULL DEFAULT '[]',
    idea_writer TEXT NOT NULL DEFAULT '',
    idea_at BIGINT NOT NULL DEFAULT 0,
    description TEXT NOT NULL DEFAULT '',
    sigil TEXT NOT NULL DEFAULT '',
    area_name TEXT NOT NULL DEFAULT '',
    place TEXT NOT NULL DEFAULT ''
);
CREATE TABLE design_contracts (
    contract TEXT PRIMARY KEY,
    design TEXT NOT NULL,
    position BIGINT NOT NULL,
    added BIGINT NOT NULL,
    UNIQUE (design, position)
);
CREATE TABLE design_edges (
    design TEXT NOT NULL,
    contract TEXT NOT NULL,
    after TEXT NOT NULL,
    created BIGINT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (contract, after)
);
CREATE TABLE contract_drafts (
    id TEXT PRIMARY KEY,
    design TEXT NOT NULL,
    repository TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    decisions TEXT NOT NULL,
    words TEXT NOT NULL,
    writer TEXT NOT NULL,
    created BIGINT NOT NULL,
    updated BIGINT NOT NULL
);
CREATE TABLE design_steps (
    step TEXT PRIMARY KEY,
    design TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('research', 'reproduce', 'discovery', 'closure')),
    subject TEXT NOT NULL,
    repository TEXT NOT NULL,
    revision TEXT NOT NULL,
    delta TEXT NOT NULL,
    created BIGINT NOT NULL,
    doing TEXT NOT NULL DEFAULT ''
);
CREATE INDEX design_steps_design ON design_steps (design);
CREATE TABLE design_questions (
    design TEXT NOT NULL,
    seq BIGINT NOT NULL,
    contract TEXT NOT NULL,
    text TEXT NOT NULL,
    options TEXT NOT NULL,         -- JSON array of strings
    recommendation TEXT NOT NULL,
    asker TEXT NOT NULL,
    asked BIGINT NOT NULL,
    answer TEXT NOT NULL DEFAULT '',
    accepted BIGINT NOT NULL DEFAULT 0,
    maker TEXT NOT NULL DEFAULT '' CHECK (maker IN ('', 'owner_serve', 'owner_conversation', 'conversation')),
    quote TEXT NOT NULL DEFAULT '',
    maker_reason TEXT NOT NULL DEFAULT '',
    delegation TEXT NOT NULL DEFAULT '',
    answerer TEXT NOT NULL DEFAULT '',
    answered BIGINT NOT NULL DEFAULT 0,
    choices TEXT NOT NULL DEFAULT '[]',
    reason TEXT NOT NULL DEFAULT '',
    concerns TEXT NOT NULL DEFAULT '[]',
    place TEXT NOT NULL DEFAULT '' CHECK (place IN ('', 'design', 'contract', 'phone')),
    finding TEXT NOT NULL DEFAULT '',
    closed_by TEXT NOT NULL DEFAULT '' CHECK (closed_by IN ('', 'accept')),
    PRIMARY KEY (design, seq)
);
CREATE TABLE design_dispositions (
    design TEXT NOT NULL,
    seq BIGINT NOT NULL,
    item TEXT NOT NULL,
    disposition TEXT NOT NULL CHECK (disposition IN ('adopted', 'rejected', 'deferred', 'open', 'revised_after_closure',
                                                     'accepted_as_risk')),
    reason TEXT NOT NULL,
    boundary TEXT NOT NULL,
    maker TEXT NOT NULL CHECK (maker IN ('owner_serve', 'owner_conversation', 'conversation')),
    quote TEXT NOT NULL,
    maker_reason TEXT NOT NULL,
    delegation TEXT NOT NULL,
    session TEXT NOT NULL,         -- a sessions row id; no reference to sessions
    at BIGINT NOT NULL,
    revised TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (design, seq)
);
CREATE TABLE design_approaches (
    design TEXT NOT NULL,
    seq BIGINT NOT NULL,
    name TEXT NOT NULL,
    shape TEXT NOT NULL,
    cost TEXT NOT NULL,
    wins TEXT NOT NULL,
    loses TEXT NOT NULL,
    reconsider TEXT NOT NULL,
    research TEXT NOT NULL,        -- JSON array of step ids
    recommended BIGINT NOT NULL CHECK (recommended IN (0, 1)),
    reason TEXT NOT NULL,
    session TEXT NOT NULL,         -- a sessions row id; no reference to sessions
    at BIGINT NOT NULL,
    PRIMARY KEY (design, seq)
);
CREATE TABLE design_approach_choices (
    design TEXT NOT NULL,
    seq BIGINT NOT NULL,
    approach BIGINT NOT NULL,
    words TEXT NOT NULL,
    maker TEXT NOT NULL CHECK (maker IN ('owner_serve', 'owner_conversation', 'conversation')),
    quote TEXT NOT NULL,
    maker_reason TEXT NOT NULL,
    delegation TEXT NOT NULL,
    session TEXT NOT NULL,         -- a sessions row id; no reference to sessions
    at BIGINT NOT NULL,
    PRIMARY KEY (design, seq)
);
CREATE TABLE design_delegations (
    design TEXT NOT NULL,
    seq BIGINT NOT NULL,
    kinds TEXT NOT NULL,           -- JSON array of strings
    message TEXT NOT NULL,
    session TEXT NOT NULL,         -- a sessions row id; no reference to sessions
    at BIGINT NOT NULL,
    PRIMARY KEY (design, seq)
);
CREATE TABLE design_conversations (
    design TEXT NOT NULL,
    seq BIGINT NOT NULL,
    session TEXT NOT NULL,         -- a sessions row id; no reference to sessions
    previous TEXT NOT NULL,        -- a sessions row id, or '' for the first; no reference to sessions
    at BIGINT NOT NULL,
    PRIMARY KEY (design, seq)
);
CREATE TABLE design_log (
    design TEXT NOT NULL,
    seq BIGINT NOT NULL,
    at BIGINT NOT NULL,
    maker TEXT NOT NULL CHECK (maker IN ('owner', 'conversation', 'orreryd')),
    session TEXT NOT NULL,         -- a sessions row id; no reference to sessions
    what TEXT NOT NULL,
    ids TEXT NOT NULL,             -- JSON array of strings
    words TEXT NOT NULL,
    place TEXT NOT NULL DEFAULT '' CHECK (place IN ('', 'design', 'contract', 'phone')),
    PRIMARY KEY (design, seq)
);
CREATE TABLE design_step_reads (
    step TEXT NOT NULL,
    contract TEXT NOT NULL,
    version BIGINT NOT NULL,      -- 0 for a draft
    PRIMARY KEY (step, contract)
);
CREATE INDEX design_step_reads_contract ON design_step_reads (contract);
CREATE TABLE contract_working (
    contract TEXT PRIMARY KEY,
    version BIGINT NOT NULL,
    body TEXT NOT NULL,
    decisions TEXT NOT NULL,
    writer TEXT NOT NULL,
    created BIGINT NOT NULL,
    updated BIGINT NOT NULL
);
CREATE TABLE contract_row_writes (
    contract TEXT NOT NULL,
    seq BIGINT NOT NULL,
    version BIGINT NOT NULL,      -- 0 for a draft
    row TEXT NOT NULL,
    action TEXT NOT NULL CHECK (action IN ('write', 'remove', 'keep', 'strike')),
    depends TEXT NOT NULL,
    words TEXT NOT NULL,
    maker TEXT NOT NULL CHECK (maker IN ('', 'owner_serve', 'owner_conversation', 'conversation')),
    quote TEXT NOT NULL,
    maker_reason TEXT NOT NULL,
    delegation TEXT NOT NULL,
    session TEXT NOT NULL,         -- a sessions row id; no reference to sessions
    at BIGINT NOT NULL,
    step TEXT NOT NULL DEFAULT '',
    value TEXT NOT NULL DEFAULT '',
    rated BIGINT NOT NULL DEFAULT 0 CHECK (rated IN (0, 1)),
    PRIMARY KEY (contract, seq)
);
CREATE TABLE contract_refusals (
    contract TEXT NOT NULL,
    seq BIGINT NOT NULL,
    version BIGINT NOT NULL,
    field TEXT NOT NULL,
    text TEXT NOT NULL,
    session TEXT NOT NULL,         -- a sessions row id; no reference to sessions
    at BIGINT NOT NULL,
    PRIMARY KEY (contract, seq)
);
CREATE TABLE contract_shown (
    contract TEXT NOT NULL,
    version BIGINT NOT NULL,
    row TEXT NOT NULL,
    at BIGINT NOT NULL,
    PRIMARY KEY (contract, version, row)
);
CREATE TABLE pushed_notices (
    pane TEXT NOT NULL,
    session TEXT NOT NULL,
    time BIGINT NOT NULL,
    host TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (host, pane, session)
);
CREATE TABLE epic_stalls (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    at BIGINT NOT NULL,
    tasks BIGINT NOT NULL,
    runs BIGINT NOT NULL,
    actions BIGINT NOT NULL,
    parked BIGINT NOT NULL DEFAULT 0,
    park BIGINT NOT NULL DEFAULT 0,
    base TEXT NOT NULL DEFAULT '',
    halted BIGINT NOT NULL DEFAULT 0 CHECK (halted IN (0, 1)),
    PRIMARY KEY (epic, seq)
);
CREATE INDEX steps_epic_open ON steps (epic, started, id) WHERE end_value = '';
CREATE TABLE evidence_captures (
    id TEXT PRIMARY KEY,
    epic TEXT NOT NULL,
    repository TEXT NOT NULL,
    step TEXT NOT NULL,
    role TEXT NOT NULL,
    runner TEXT NOT NULL,
    commit_sha TEXT NOT NULL,
    argv TEXT NOT NULL,
    files TEXT NOT NULL,
    limit_seconds BIGINT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('running', 'ended')),
    grant_id TEXT NOT NULL DEFAULT '',
    holder TEXT NOT NULL DEFAULT '',
    exit BIGINT NOT NULL DEFAULT 0,
    timed_out BIGINT NOT NULL DEFAULT 0,
    not_captured TEXT NOT NULL DEFAULT '',
    log_hash TEXT NOT NULL DEFAULT '',
    log_bytes BIGINT NOT NULL DEFAULT 0,
    stderr_hash TEXT NOT NULL DEFAULT '',
    stderr_bytes BIGINT NOT NULL DEFAULT 0,
    created BIGINT NOT NULL,
    ended BIGINT NOT NULL DEFAULT 0,
    started BIGINT NOT NULL DEFAULT 0,
    cpu_usec BIGINT,
    peak_bytes BIGINT,
    settled BIGINT NOT NULL DEFAULT 0,
    design TEXT NOT NULL DEFAULT '',
    sheet TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL DEFAULT '',
    host TEXT NOT NULL DEFAULT ''
);
CREATE INDEX evidence_captures_repository_commit ON evidence_captures (repository, commit_sha);
CREATE TABLE evidence_capture_files (
    capture TEXT NOT NULL,
    position BIGINT NOT NULL,
    path TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('kept', 'missing', 'over_cap')),
    hash TEXT NOT NULL DEFAULT '',
    blob TEXT NOT NULL DEFAULT '',
    size BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (capture, position)
);
CREATE TABLE evidence_capture_briefs (
    capture TEXT NOT NULL,
    run TEXT NOT NULL,
    PRIMARY KEY (capture, run)
);
CREATE TABLE evidence_gatherers (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    step TEXT NOT NULL,
    started BIGINT NOT NULL,
    ended BIGINT NOT NULL DEFAULT 0,
    progress BIGINT NOT NULL DEFAULT 0,
    end_reason TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, seq)
);
CREATE UNIQUE INDEX evidence_gatherers_step ON evidence_gatherers (step);
CREATE UNIQUE INDEX evidence_gatherers_running ON evidence_gatherers (epic) WHERE ended = 0;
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
    steps.doing,
    steps.verdicts,
    steps.status,
    steps.end_value,
    steps.reason,
    steps.ended,
    steps.epic,
    steps.task,
    steps.purpose,
    steps.gate_name,
    steps.gate_limit,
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
CREATE TABLE gate_triages (
    epic TEXT NOT NULL,
    check_id TEXT NOT NULL,
    path TEXT NOT NULL,
    step TEXT NOT NULL,
    verdict TEXT NOT NULL CHECK (verdict IN ('environment', 'flake', 'change')),
    evidence TEXT NOT NULL DEFAULT '',
    citation TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    created BIGINT NOT NULL,
    PRIMARY KEY (epic, check_id)
);
CREATE TABLE epic_question_calls (
    epic TEXT NOT NULL,
    question BIGINT NOT NULL,
    turn BIGINT NOT NULL,
    call TEXT NOT NULL CHECK (call IN ('stands', 'overtaken')),
    reason TEXT NOT NULL,
    PRIMARY KEY (epic, question, turn)
);
CREATE TABLE archived_notice_history_limits (
    id BIGINT PRIMARY KEY,
    pane TEXT NOT NULL,
    session TEXT NOT NULL,
    epic TEXT NOT NULL,
    limit_key TEXT NOT NULL,
    alert TEXT NOT NULL,
    state TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    block TEXT NOT NULL,
    block_ref TEXT NOT NULL,
    time BIGINT NOT NULL,
    read BOOLEAN NOT NULL,
    host TEXT NOT NULL,
    archived BIGINT NOT NULL
);
CREATE TABLE archived_release_integrator_rounds (
    epic TEXT NOT NULL,
    part TEXT NOT NULL,
    position BIGINT NOT NULL,
    attempt BIGINT NOT NULL,
    step TEXT NOT NULL,
    start TEXT NOT NULL,
    head TEXT NOT NULL,
    finish TEXT NOT NULL,
    commits TEXT NOT NULL,
    evidence TEXT NOT NULL,
    passed BOOLEAN NOT NULL,
    reason TEXT NOT NULL,
    at BIGINT NOT NULL,
    archived BIGINT NOT NULL,
    PRIMARY KEY (epic, part, position, attempt)
);
CREATE TABLE evidence_brief_gatherers (
    run TEXT NOT NULL,
    step TEXT NOT NULL,
    PRIMARY KEY (run, step)
);
CREATE TABLE evidence_runs (
    source_ordinal BIGINT NOT NULL UNIQUE DEFAULT orrery_internal.next_cursor('evidence_runs'),
    id TEXT PRIMARY KEY,
    epic TEXT NOT NULL,
    item TEXT NOT NULL,
    revision TEXT NOT NULL,
    phase TEXT NOT NULL CHECK (phase IN ('red', 'green')),
    source TEXT NOT NULL CHECK (source IN ('captured', 'supplied')),
    state TEXT NOT NULL CHECK (state IN ('waiting', 'gathering', 'judging', 'ended')),
    spec TEXT NOT NULL,
    grant_id TEXT NOT NULL DEFAULT '',
    holder TEXT NOT NULL DEFAULT '',
    exit BIGINT NOT NULL DEFAULT 0,
    timed_out BIGINT NOT NULL DEFAULT 0,
    not_captured TEXT NOT NULL DEFAULT '',
    log_hash TEXT NOT NULL DEFAULT '',
    log_bytes BIGINT NOT NULL DEFAULT 0,
    judge_step TEXT NOT NULL DEFAULT '',
    judges BIGINT NOT NULL DEFAULT 0,
    verdict TEXT NOT NULL DEFAULT '' CHECK (verdict IN ('', 'holds', 'fails', 'undetermined')),
    judge_reason TEXT NOT NULL DEFAULT '',
    passed BIGINT NOT NULL DEFAULT 0,
    created BIGINT NOT NULL,
    ended BIGINT NOT NULL DEFAULT 0,
    stderr_hash TEXT NOT NULL DEFAULT '',
    stderr_bytes BIGINT NOT NULL DEFAULT 0,
    capture TEXT NOT NULL DEFAULT '',
    gatherer TEXT NOT NULL DEFAULT '',
    retried BIGINT NOT NULL DEFAULT 0 CHECK (retried IN (0, 1))
);
CREATE INDEX evidence_runs_epic_created ON evidence_runs (epic, created);
CREATE TABLE repro_rulings (
    epic TEXT NOT NULL,
    repro_check TEXT NOT NULL,
    judge BIGINT NOT NULL,
    step TEXT NOT NULL DEFAULT '',
    verdict TEXT NOT NULL DEFAULT '' CHECK (verdict IN ('', 'holds', 'fails', 'undetermined')),
    reason TEXT NOT NULL DEFAULT '',
    created BIGINT NOT NULL,
    step_end TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, repro_check, judge)
);
CREATE INDEX epic_node_checks_step ON epic_node_checks (step) WHERE step != '';
CREATE TABLE archived_met_at_base (
    epic TEXT NOT NULL,
    question BIGINT NOT NULL,
    path TEXT NOT NULL,
    attempt BIGINT NOT NULL,
    requirements TEXT NOT NULL,
    run_added BIGINT NOT NULL CHECK (run_added IN (0, 1)),
    archived BIGINT NOT NULL,
    PRIMARY KEY (epic, question)
);
CREATE TABLE archived_met_at_base_drops (
    epic TEXT NOT NULL,
    position BIGINT NOT NULL,
    requirement TEXT NOT NULL,
    dropped_by BIGINT NOT NULL,
    archived BIGINT NOT NULL,
    PRIMARY KEY (epic, position)
);
CREATE TABLE archived_met_at_base_epics (
    id TEXT PRIMARY KEY,
    phase TEXT NOT NULL,
    closed_by TEXT NOT NULL,
    parked TEXT NOT NULL,
    park_class TEXT NOT NULL,
    paused BIGINT NOT NULL,
    pause_source TEXT NOT NULL,
    archived BIGINT NOT NULL
);
CREATE TABLE archived_met_at_base_questions (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    state TEXT NOT NULL,
    choices TEXT NOT NULL,
    recommended TEXT NOT NULL,
    why TEXT NOT NULL,
    confidence TEXT NOT NULL,
    archived BIGINT NOT NULL,
    PRIMARY KEY (epic, seq)
);
CREATE TABLE put_off_questions (
    kind TEXT NOT NULL,
    session_id TEXT NOT NULL,
    question TEXT NOT NULL,
    put_off_at BIGINT NOT NULL,
    host TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (kind, host, session_id, question)
);
CREATE TABLE grant_members (
    host TEXT NOT NULL,
    member TEXT NOT NULL,
    grant_id TEXT NOT NULL,
    pool TEXT NOT NULL,
    position BIGINT NOT NULL,
    PRIMARY KEY (host, member)
);
CREATE TABLE holds (
    host TEXT NOT NULL,
    member TEXT NOT NULL,
    since BIGINT NOT NULL,
    PRIMARY KEY (host, member)
);
CREATE INDEX notice_history_key ON notice_history (host, pane, session, epic, alert, design, design_epic,
    design_contract, design_question, design_step, id);
CREATE TABLE design_notices_told (
    design TEXT NOT NULL DEFAULT '',
    epic TEXT NOT NULL DEFAULT '',
    contract TEXT NOT NULL DEFAULT '',
    question TEXT NOT NULL DEFAULT '',
    step TEXT NOT NULL DEFAULT '',
    told BIGINT NOT NULL,
    PRIMARY KEY (design, epic, contract, question, step)
);
CREATE TABLE epic_waits (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    words TEXT NOT NULL,
    until TEXT NOT NULL,
    decision TEXT NOT NULL,
    start BIGINT NOT NULL,
    check_every BIGINT NOT NULL,
    max_wait BIGINT NOT NULL,
    next_check BIGINT NOT NULL,
    deadline BIGINT NOT NULL,
    checks BIGINT NOT NULL DEFAULT 0,
    wakes BIGINT NOT NULL DEFAULT 0,
    seen TEXT NOT NULL DEFAULT '[]',
    state TEXT NOT NULL CHECK (state IN ('standing', 'ended')),
    ended BIGINT NOT NULL DEFAULT 0,
    ended_by TEXT NOT NULL DEFAULT '',
    deadline_question BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (epic, seq)
);
CREATE UNIQUE INDEX epic_waits_standing ON epic_waits (epic) WHERE state = 'standing';
CREATE TABLE planner_action_waits (
    epic TEXT NOT NULL,
    turn BIGINT NOT NULL,
    position BIGINT NOT NULL,
    words TEXT NOT NULL,
    until TEXT NOT NULL,
    check_every BIGINT NOT NULL,
    max_wait BIGINT NOT NULL,
    PRIMARY KEY (epic, turn, position)
);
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
CREATE TABLE pushed_account_notices (
    account_key TEXT PRIMARY KEY,
    time BIGINT NOT NULL
);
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
CREATE TABLE pushed_design_notices (
    design TEXT NOT NULL,
    design_epic TEXT NOT NULL,
    design_contract TEXT NOT NULL,
    design_question TEXT NOT NULL,
    design_step TEXT NOT NULL,
    time BIGINT NOT NULL,
    PRIMARY KEY (design, design_epic, design_contract, design_question, design_step)
);
CREATE INDEX evidence_capture_briefs_run ON evidence_capture_briefs (run);
CREATE TABLE step_caller_wakes (
    step TEXT NOT NULL,
    wake_id TEXT NOT NULL,
    cause TEXT NOT NULL,
    created BIGINT NOT NULL,
    PRIMARY KEY (step, wake_id)
);
CREATE TABLE epic_host_calls (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    call TEXT NOT NULL,
    key TEXT NOT NULL DEFAULT '',
    host TEXT NOT NULL,
    started_at BIGINT NOT NULL,
    ended_at BIGINT,
    outcome TEXT NOT NULL DEFAULT '',
    detail TEXT NOT NULL DEFAULT '',
    result BYTEA,
    PRIMARY KEY (epic, seq)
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
CREATE TABLE failure_items (
    id BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('failure_items'),
    repository TEXT NOT NULL,
    package TEXT NOT NULL,
    test TEXT NOT NULL,
    file TEXT NOT NULL,
    sign TEXT NOT NULL,
    kind TEXT NOT NULL,
    description TEXT NOT NULL,
    state TEXT NOT NULL,
    words TEXT NOT NULL DEFAULT '',
    created BIGINT NOT NULL,
    changed BIGINT NOT NULL,
    fixing_epic TEXT NOT NULL DEFAULT '',
    maker TEXT NOT NULL DEFAULT '' CHECK (maker IN ('', 'owner_serve', 'owner_conversation', 'conversation')),
    maker_quote TEXT NOT NULL DEFAULT '',
    maker_reason TEXT NOT NULL DEFAULT '',
    maker_session TEXT NOT NULL DEFAULT '',
    maker_design TEXT NOT NULL DEFAULT '',
    maker_delegation BIGINT NOT NULL DEFAULT 0,
    UNIQUE (repository, package, test, file, sign, kind)
);
CREATE TABLE failure_occurrences (
    id BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('failure_occurrences'),
    item BIGINT NOT NULL,
    epic TEXT NOT NULL,
    source TEXT NOT NULL,
    commit_id TEXT NOT NULL,
    ruling TEXT NOT NULL,
    key_lines TEXT NOT NULL,
    description TEXT NOT NULL,
    created BIGINT NOT NULL,
    UNIQUE (source, item)
);
CREATE TABLE host_inbox (
    id BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('host_inbox'),
    host TEXT NOT NULL,
    kind BIGINT NOT NULL,
    work BYTEA NOT NULL,
    queued BIGINT NOT NULL,
    taken BIGINT NULL,
    settled BIGINT NULL,
    result BYTEA NULL,
    owner_epic TEXT NULL,
    owner_seq BIGINT NULL,
    follow TEXT NULL
);
CREATE INDEX host_inbox_host_id ON host_inbox (host, id);
CREATE INDEX host_inbox_settled ON host_inbox (settled);
CREATE TABLE contract_states (
    contract TEXT NOT NULL,
    seq BIGINT NOT NULL,          -- counted from 1
    state TEXT NOT NULL,
    version BIGINT NOT NULL,
    session TEXT NOT NULL,         -- '' for the owner; no reference to sessions
    words TEXT NOT NULL,
    at BIGINT NOT NULL,
    base TEXT NOT NULL DEFAULT '',
    maker TEXT NOT NULL DEFAULT '' CHECK (maker IN ('', 'owner_serve', 'owner_conversation', 'conversation')),
    quote TEXT NOT NULL DEFAULT '',
    maker_reason TEXT NOT NULL DEFAULT '',
    delegation TEXT NOT NULL DEFAULT '',
    accepted_open TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (contract, seq)
);
CREATE TABLE epic_task_versions (
    epic TEXT NOT NULL,
    task BIGINT NOT NULL,
    version BIGINT NOT NULL,
    source TEXT NOT NULL
        CHECK (source IN ('planner', 'orchestrator', 'grant', 'rescue', 'approach', 'carry', 'send_back')),
    decision TEXT NOT NULL DEFAULT '',
    step TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL,
    deliverable TEXT,
    files TEXT,
    test_changes TEXT,
    gate TEXT,
    evidence TEXT,
    state TEXT NOT NULL DEFAULT 'applied' CHECK (state IN ('checking', 'applied', 'refused')),
    red_run TEXT NOT NULL DEFAULT '',
    refusal TEXT NOT NULL DEFAULT '',
    created BIGINT NOT NULL,
    settled BIGINT NOT NULL DEFAULT 0,
    writer TEXT NOT NULL DEFAULT '',
    writer_reason TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (epic, task, version)
);
CREATE INDEX host_inbox_follow ON host_inbox (host, follow);
CREATE INDEX pane_sends_host_pane_at ON pane_sends (host, pane, at);
CREATE TABLE process_run_tests (
    run BIGINT NOT NULL,
    name TEXT NOT NULL,
    package TEXT NOT NULL DEFAULT '',
    duration_usec BIGINT NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('pass', 'fail', 'skip'))
);
CREATE TABLE epic_review_slowdowns (
    epic TEXT PRIMARY KEY,
    revision TEXT NOT NULL,
    slowdowns TEXT NOT NULL
);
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
CREATE TABLE evidence_gatherer_failures (
    epic TEXT PRIMARY KEY,
    at BIGINT NOT NULL,
    reason TEXT NOT NULL
);
CREATE INDEX host_inbox_unsettled ON host_inbox (host, id) WHERE settled IS NULL;
CREATE INDEX sessions_host_live ON sessions (host, server, id) WHERE kind = '';
CREATE TABLE blueprint_sheets (
    design TEXT NOT NULL,
    id TEXT NOT NULL,
    kind TEXT NOT NULL,
    family BIGINT NOT NULL CHECK (family IN (0, 1, 2, 3)),
    name TEXT NOT NULL,
    side_effect BIGINT NOT NULL CHECK (side_effect IN (0, 1)),
    captured BIGINT NOT NULL CHECK (captured IN (0, 1)),
    capture_artifact_kind TEXT NULL,
    PRIMARY KEY (design, id)
);
CREATE TABLE blueprint_capture_lists (
    design TEXT NOT NULL,
    sheet TEXT NOT NULL,
    list TEXT NOT NULL CHECK (list IN ('harness_paths', 'argv')),
    position BIGINT NOT NULL,
    value TEXT NOT NULL,
    PRIMARY KEY (design, sheet, list, position)
);
CREATE TABLE blueprint_revisions (
    design TEXT NOT NULL,
    sheet TEXT NOT NULL,
    number BIGINT NOT NULL,
    sentence TEXT NOT NULL,
    artifact_hash TEXT NOT NULL,
    first_picture_hash TEXT NOT NULL,
    final_picture_hash TEXT NOT NULL,
    what_changed TEXT NOT NULL,
    self_check TEXT NOT NULL,
    PRIMARY KEY (design, sheet, number)
);
CREATE TABLE blueprint_judge_notes (
    design TEXT NOT NULL,
    sheet TEXT NOT NULL,
    number BIGINT NOT NULL,
    position BIGINT NOT NULL,
    what TEXT NOT NULL,
    text TEXT NOT NULL,
    PRIMARY KEY (design, sheet, number, position)
);
CREATE TABLE blueprint_regions (
    design TEXT NOT NULL,
    sheet TEXT NOT NULL,
    region TEXT NOT NULL,
    place_x DOUBLE PRECISION NULL,
    place_y DOUBLE PRECISION NULL,
    place_width DOUBLE PRECISION NULL,
    place_height DOUBLE PRECISION NULL,
    text TEXT NOT NULL,
    disposition BIGINT NOT NULL CHECK (disposition IN (0, 1, 2, 3, 4, 5)),
    wont_build_why TEXT NOT NULL,
    how_checked TEXT NOT NULL,
    unchecked BIGINT NOT NULL CHECK (unchecked IN (0, 1)),
    PRIMARY KEY (design, sheet, region)
);
CREATE TABLE blueprint_region_epics (
    design TEXT NOT NULL,
    sheet TEXT NOT NULL,
    region TEXT NOT NULL,
    position BIGINT NOT NULL,
    epic TEXT NOT NULL,
    PRIMARY KEY (design, sheet, region, position)
);
CREATE TABLE blueprint_pins (
    design TEXT NOT NULL,
    number BIGINT NOT NULL,
    sheet TEXT NOT NULL,
    region TEXT NOT NULL,
    words TEXT NOT NULL,
    requirement TEXT NOT NULL,
    epic TEXT NOT NULL,
    moved_at_revision BIGINT NOT NULL DEFAULT 0,
    contract TEXT NOT NULL DEFAULT '',
    contract_version BIGINT NOT NULL DEFAULT 0,
    plan_revision BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (design, number)
);
CREATE TABLE blueprint_captures (
    design TEXT NOT NULL,
    id TEXT NOT NULL,
    kind BIGINT NOT NULL CHECK (kind IN (0, 1, 2, 3, 4, 5, 6, 7)),
    epic TEXT NOT NULL,
    ordinal BIGINT NOT NULL,
    commit_sha TEXT NOT NULL,
    time BIGINT NOT NULL,
    PRIMARY KEY (design, id)
);
CREATE TABLE blueprint_diffs (
    design TEXT NOT NULL,
    capture TEXT NOT NULL,
    sheet TEXT NOT NULL,
    PRIMARY KEY (design, capture, sheet)
);
CREATE TABLE blueprint_diff_changes (
    design TEXT NOT NULL,
    capture TEXT NOT NULL,
    sheet TEXT NOT NULL,
    region TEXT NOT NULL,
    merged BIGINT NOT NULL CHECK (merged IN (0, 1)),
    PRIMARY KEY (design, capture, sheet, region)
);
CREATE TABLE blueprint_diff_change_epics (
    design TEXT NOT NULL,
    capture TEXT NOT NULL,
    sheet TEXT NOT NULL,
    region TEXT NOT NULL,
    position BIGINT NOT NULL,
    epic TEXT NOT NULL,
    PRIMARY KEY (design, capture, sheet, region, position)
);
CREATE TABLE blueprint_restyled (
    design TEXT NOT NULL,
    capture TEXT NOT NULL,
    sheet TEXT NOT NULL,
    region TEXT NOT NULL,
    base_picture_hash TEXT NOT NULL,
    tip_picture_hash TEXT NOT NULL,
    PRIMARY KEY (design, capture, sheet, region)
);
CREATE TABLE blueprint_verdicts (
    design TEXT NOT NULL,
    pin BIGINT NOT NULL,
    capture TEXT NOT NULL,
    outcome BIGINT NOT NULL CHECK (outcome IN (0, 1, 2, 3)),
    PRIMARY KEY (design, pin, capture)
);
CREATE TABLE blueprint_verdict_findings (
    design TEXT NOT NULL,
    pin BIGINT NOT NULL,
    capture TEXT NOT NULL,
    position BIGINT NOT NULL,
    claim TEXT NOT NULL,
    observed TEXT NOT NULL,
    material BIGINT NOT NULL CHECK (material IN (0, 1)),
    PRIMARY KEY (design, pin, capture, position)
);
CREATE TABLE blueprint_strays (
    design TEXT NOT NULL,
    position BIGINT NOT NULL,
    what TEXT NOT NULL,
    epic TEXT NOT NULL,
    raised_to_owner BIGINT NOT NULL CHECK (raised_to_owner IN (0, 1)),
    planner_reason TEXT NOT NULL,
    PRIMARY KEY (design, position)
);
CREATE TABLE blueprint_landing_sentences (
    design TEXT NOT NULL,
    epic TEXT NOT NULL,
    sheet TEXT NOT NULL,
    will TEXT NOT NULL,
    did TEXT NOT NULL,
    PRIMARY KEY (design, epic, sheet)
);
CREATE TABLE field_places (
    dir TEXT NOT NULL,
    piece TEXT NOT NULL,
    cell_col BIGINT NOT NULL,
    cell_row BIGINT NOT NULL,
    PRIMARY KEY (dir, piece)
);
CREATE TABLE field_clusters (
    dir TEXT NOT NULL,
    id TEXT NOT NULL,
    name TEXT NOT NULL,
    hue TEXT NOT NULL,
    named_by TEXT NOT NULL DEFAULT '',
    anchor TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (dir, id)
);
CREATE TABLE field_events (
    seq BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('field_events'),
    dir TEXT NOT NULL,
    time BIGINT NOT NULL,
    kind TEXT NOT NULL,
    event BYTEA NOT NULL
);
CREATE INDEX field_events_dir_seq ON field_events (dir, seq);
CREATE TABLE field_looked (
    dir TEXT NOT NULL,
    login TEXT NOT NULL,
    seq BIGINT NOT NULL,
    at BIGINT NOT NULL,
    PRIMARY KEY (dir, login)
);
CREATE TABLE field_piece_words (
    dir TEXT NOT NULL,
    piece TEXT NOT NULL,
    title TEXT NOT NULL,
    description TEXT NOT NULL,
    real_name TEXT NOT NULL DEFAULT '',
    title_by TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (dir, piece)
);
CREATE TABLE field_reorganize (
    dir TEXT NOT NULL,
    suggestion TEXT NOT NULL,
    position BIGINT NOT NULL,
    name TEXT NOT NULL,
    reason TEXT NOT NULL,
    hue TEXT NOT NULL,
    accepted BIGINT NULL CHECK (accepted IS NULL OR accepted IN (0, 1)),
    PRIMARY KEY (dir, suggestion)
);
CREATE TABLE field_reorganize_moves (
    dir TEXT NOT NULL,
    suggestion TEXT NOT NULL,
    piece TEXT NOT NULL,
    cell_col BIGINT NOT NULL,
    cell_row BIGINT NOT NULL,
    PRIMARY KEY (dir, suggestion, piece)
);
CREATE TABLE fleet_machines (
    machine TEXT PRIMARY KEY,
    cpus BIGINT NOT NULL,
    mem_bytes BIGINT NOT NULL,
    updated BIGINT NOT NULL
);
CREATE TABLE fleet_waits (
    request TEXT PRIMARY KEY,
    arrival BIGINT NOT NULL
);
CREATE TABLE fleet_hosts (
    name TEXT PRIMARY KEY,
    class TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('launching', 'live', 'gone')),
    cpus BIGINT,
    mem_bytes BIGINT,
    gpus BIGINT,
    vram_bytes BIGINT,
    listed BIGINT
);
CREATE TABLE epic_main_takes (
    epic TEXT NOT NULL,
    seq BIGINT NOT NULL,
    path TEXT NOT NULL,
    created BIGINT NOT NULL,
    PRIMARY KEY (epic, seq)
);
CREATE TABLE run_rulings (
    id BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('run_rulings'),
    "grant" TEXT NOT NULL,
    epic TEXT NOT NULL DEFAULT '',
    task TEXT NOT NULL DEFAULT '',
    at BIGINT NOT NULL,
    who TEXT NOT NULL,
    woke TEXT NOT NULL DEFAULT '',
    choice TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    next_look BIGINT
);
CREATE INDEX run_rulings_grant_at ON run_rulings ("grant", at);
CREATE TABLE pending_work (
    session TEXT NOT NULL,
    kind TEXT NOT NULL,
    work TEXT NOT NULL,
    event TEXT NOT NULL,
    started BIGINT NOT NULL,
    ended BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (kind, work)
);
CREATE INDEX pending_work_session ON pending_work (session);
CREATE TABLE command_runs (
    id BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('command_runs'),
    caller TEXT NOT NULL,
    host TEXT NOT NULL,
    dir TEXT NOT NULL,
    repository TEXT NOT NULL,
    argv TEXT NOT NULL,
    run TEXT NOT NULL,
    limit_seconds BIGINT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('queued', 'running', 'ended')),
    grant_id TEXT NOT NULL DEFAULT '',
    holder TEXT NOT NULL DEFAULT '',
    machine TEXT NOT NULL DEFAULT '',
    launched BIGINT,
    created BIGINT,
    end_state TEXT NOT NULL DEFAULT '' CHECK (end_state IN ('', 'exited', 'limit', 'stopped', 'not run', 'lost')),
    exit BIGINT NOT NULL DEFAULT 0,
    reason TEXT NOT NULL DEFAULT '',
    stdout BYTEA NOT NULL DEFAULT ''::bytea,
    stderr BYTEA NOT NULL DEFAULT ''::bytea,
    stdout_from BIGINT NOT NULL DEFAULT 0,
    stderr_from BIGINT NOT NULL DEFAULT 0,
    ended BIGINT,
    source_stamp TEXT NOT NULL DEFAULT '',
    producer BIGINT,
    action TEXT NOT NULL DEFAULT '',
    fenced BIGINT NOT NULL DEFAULT 0,
    admitted BIGINT NOT NULL DEFAULT 0,
    legacy_watch BIGINT NOT NULL DEFAULT 1
);
CREATE TABLE process_runs (
    id BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('process_runs'),
    kind TEXT NOT NULL CHECK (kind IN ('step gate', 'node check', 'capture', 'release step', 'implementer command', 'command')),
    repository TEXT NOT NULL DEFAULT '',
    epic TEXT NOT NULL DEFAULT '',
    task TEXT NOT NULL DEFAULT '',
    step TEXT NOT NULL DEFAULT '',
    gate TEXT NOT NULL DEFAULT '',
    round BIGINT NOT NULL DEFAULT 0,
    host TEXT NOT NULL DEFAULT '',
    argv TEXT NOT NULL DEFAULT '[]',
    command TEXT NOT NULL DEFAULT '',
    command_key TEXT NOT NULL DEFAULT '',
    workspace TEXT NOT NULL DEFAULT '',
    revision TEXT NOT NULL DEFAULT '',
    started BIGINT,
    ended BIGINT,
    run_usec BIGINT NOT NULL DEFAULT 0,
    exit BIGINT,
    killed BIGINT,
    cpu_usec BIGINT,
    peak_bytes BIGINT,
    host_load_start DOUBLE PRECISION,
    host_load_end DOUBLE PRECISION,
    machine TEXT NOT NULL DEFAULT '',
    machine_instance TEXT NOT NULL DEFAULT '',
    machine_load_start DOUBLE PRECISION,
    machine_load_end DOUBLE PRECISION,
    output TEXT NOT NULL DEFAULT '',
    queued_at BIGINT,
    granted_at BIGINT,
    work_usec BIGINT,
    runner TEXT NOT NULL DEFAULT '',
    gpu DOUBLE PRECISION,
    peak_vram_bytes BIGINT,
    longest_stall_usec BIGINT,
    held_usec BIGINT,
    "grant" TEXT NOT NULL DEFAULT '',
    stop_choice TEXT NOT NULL DEFAULT '',
    stop_reason TEXT NOT NULL DEFAULT '',
    no_output BIGINT NOT NULL DEFAULT 0,
    key_lines TEXT NOT NULL DEFAULT '[]',
    stdout TEXT NOT NULL DEFAULT '',
    stderr TEXT NOT NULL DEFAULT ''
);
CREATE INDEX process_runs_repository_ended ON process_runs (repository, ended);
-- Commands can contain entire scripts. Equality lookup must not require the
-- argument list or command key to fit in a B-tree index tuple.
CREATE INDEX process_runs_repository_argv ON process_runs USING hash (argv);
CREATE INDEX process_runs_repository_kind ON process_runs (repository, kind);
CREATE INDEX process_runs_repository_command_key ON process_runs USING hash (command_key);
CREATE TABLE delivery_agreements (
    design TEXT PRIMARY KEY,
    contract TEXT NOT NULL UNIQUE
);
CREATE TABLE delivery_plans (
    contract TEXT NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    version BIGINT NOT NULL,
    body TEXT NOT NULL,
    PRIMARY KEY (contract, revision)
);
CREATE INDEX delivery_plans_version ON delivery_plans(contract, version, revision);
CREATE TABLE delivery_changes (
    source_ordinal BIGINT NOT NULL UNIQUE DEFAULT orrery_internal.next_cursor('delivery_changes'),
    change_id TEXT NOT NULL,
    contract TEXT NOT NULL,
    revision BIGINT NOT NULL,
    version BIGINT NOT NULL,
    number BIGINT NOT NULL CHECK (number > 0),
    colour_index BIGINT NOT NULL,
    authorized_version BIGINT NOT NULL,
    authorized_plan BIGINT NOT NULL,
    PRIMARY KEY (contract, revision, change_id),
    UNIQUE (contract, revision, number)
);
CREATE INDEX delivery_changes_parent ON delivery_changes(change_id, revision);
CREATE INDEX delivery_changes_number ON delivery_changes(contract, number);
CREATE TABLE delivery_decisions (
    contract TEXT NOT NULL,
    seq BIGINT NOT NULL,
    action TEXT NOT NULL,
    version BIGINT NOT NULL,
    plan BIGINT NOT NULL,
    actor TEXT NOT NULL,
    session TEXT NOT NULL,
    at BIGINT NOT NULL,
    reason TEXT NOT NULL,
    quote TEXT NOT NULL,
    pending_body TEXT NOT NULL,
    pending_plan TEXT NOT NULL,
    snapshot TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (contract, seq)
);

CREATE TABLE delivery_proofs (
    run TEXT NOT NULL,
    contract TEXT NOT NULL,
    version BIGINT NOT NULL,
    plan BIGINT NOT NULL,
    change_id TEXT NOT NULL,
    task BIGINT NOT NULL,
    requirement TEXT NOT NULL,
    target TEXT NOT NULL,
    PRIMARY KEY (run, requirement)
);
CREATE INDEX delivery_proofs_by_plan ON delivery_proofs(contract, plan, requirement);

CREATE TABLE delivery_judgments (
    contract TEXT NOT NULL,
    version BIGINT NOT NULL,
    plan BIGINT NOT NULL,
    snapshot TEXT NOT NULL,
    body TEXT NOT NULL,
    at BIGINT NOT NULL,
    PRIMARY KEY (contract, version, plan, snapshot)
);

CREATE TABLE delivery_holds (
    epic TEXT PRIMARY KEY,
    revision BIGINT NOT NULL CHECK (revision > 0),
    predecessors TEXT NOT NULL,
    told TEXT NOT NULL DEFAULT '',
    told_at BIGINT NOT NULL DEFAULT 0,
    generation BIGINT NOT NULL DEFAULT 0
);
CREATE TABLE delivery_attention (
    contract TEXT PRIMARY KEY,
    generation BIGINT NOT NULL,
    state TEXT NOT NULL,
    snapshot TEXT NOT NULL,
    words TEXT NOT NULL,
    at BIGINT NOT NULL
);
CREATE TABLE delivery_designs (
    design TEXT PRIMARY KEY
);

CREATE VIEW session_usage_keys AS
SELECT id, kind, CAST(COALESCE(NULLIF(native_thread, ''), claude_session) AS TEXT) AS usage_key
FROM sessions;
CREATE INDEX sessions_usage_key ON sessions ((COALESCE(NULLIF(native_thread, ''), claude_session)));
CREATE VIEW step_session_listings AS
SELECT step_listings.*,
       CAST(COALESCE(sessions.harness, '') AS TEXT) AS harness,
       CAST(COALESCE(sessions.model, '') AS TEXT) AS model
FROM step_listings LEFT JOIN sessions ON sessions.id = step_listings.id AND sessions.kind = 'step';
CREATE VIEW step_details AS
SELECT steps.*,
       CAST(COALESCE(sessions.harness, '') AS TEXT) AS harness,
       CAST(COALESCE(sessions.model, '') AS TEXT) AS model
FROM steps LEFT JOIN sessions ON sessions.id = steps.id AND sessions.kind = 'step';
CREATE TABLE fleet_requests (
    request_id TEXT NOT NULL PRIMARY KEY CHECK (request_id <> ''),
    arrived_usec BIGINT NOT NULL,
    request_pb BYTEA NOT NULL CHECK (length(request_pb) > 0)
);
CREATE INDEX fleet_request_age ON fleet_requests(arrived_usec, request_id);
CREATE TABLE fleet_work_pins (
    repository TEXT NOT NULL CHECK (repository <> ''),
    work_kind BIGINT NOT NULL CHECK (work_kind > 0),
    work_id TEXT NOT NULL CHECK (work_id <> ''),
    request_id TEXT NOT NULL,
    PRIMARY KEY (repository, work_kind, work_id)
);
CREATE INDEX fleet_pins_by_request ON fleet_work_pins(request_id);
CREATE TABLE fleet_records (
    record_id TEXT NOT NULL PRIMARY KEY CHECK (record_id <> ''),
    request_id TEXT NOT NULL,
    sequence BIGINT NOT NULL CHECK (sequence > 0),
    body_tag BIGINT NOT NULL CHECK (body_tag > 0),
    supersedes TEXT CHECK (supersedes <> record_id),
    record_pb BYTEA NOT NULL CHECK (length(record_pb) > 0),
    UNIQUE (request_id, sequence),
    UNIQUE (request_id, record_id)
);
CREATE UNIQUE INDEX fleet_successor ON fleet_records(supersedes) WHERE supersedes IS NOT NULL;
CREATE TABLE fleet_capacity_entries (
    slot TEXT NOT NULL CHECK (slot <> ''),
    revision BIGINT NOT NULL CHECK (revision > 0),
    entry_id TEXT NOT NULL UNIQUE CHECK (entry_id <> ''),
    ruling_id TEXT UNIQUE CHECK (ruling_id <> ''),
    intent_id TEXT UNIQUE CHECK (intent_id <> ''),
    intent_ruling TEXT UNIQUE,
    receipt_id TEXT UNIQUE CHECK (receipt_id <> ''),
    receipt_for TEXT UNIQUE,
    due_usec BIGINT,
    entry_blob BYTEA NOT NULL CHECK (length(entry_blob) > 0),
    PRIMARY KEY (slot, revision),
    UNIQUE (slot, ruling_id),
    UNIQUE (slot, intent_id),
    CHECK ((intent_id IS NULL) = (intent_ruling IS NULL)),
    CHECK ((receipt_id IS NULL) = (receipt_for IS NULL)),
    CHECK (receipt_for <> intent_id)
);
CREATE INDEX fleet_capacity_due ON fleet_capacity_entries(due_usec, slot) WHERE due_usec IS NOT NULL;

CREATE TABLE fleet_capacity_accounts (
    attempt_id TEXT NOT NULL PRIMARY KEY,
    request_id TEXT NOT NULL,
    result_id TEXT NOT NULL UNIQUE,
    wake_id TEXT NOT NULL UNIQUE,
    entry_id TEXT NOT NULL
);
CREATE INDEX fleet_capacity_by_entry ON fleet_capacity_accounts(entry_id);

CREATE TABLE fleet_ruling_head (
    singleton BIGINT NOT NULL PRIMARY KEY CHECK (singleton = 1),
    generation BIGINT NOT NULL CHECK (generation >= 0)
);
CREATE TABLE fleet_queue (
    request_id TEXT NOT NULL PRIMARY KEY CHECK (request_id <> ''),
    bound_id TEXT UNIQUE,
    diagnostic TEXT,
    arrived_usec BIGINT NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    state TEXT NOT NULL CHECK (state <> ''),
    previous_attempt TEXT,
    CHECK ((bound_id IS NOT NULL AND bound_id = request_id AND diagnostic IS NULL)
        OR (bound_id IS NULL AND diagnostic IS NOT NULL AND length(diagnostic) > 0 AND previous_attempt IS NULL))
);
CREATE INDEX fleet_queue_age ON fleet_queue(arrived_usec, request_id);
CREATE TABLE fleet_snapshots (
    snapshot_id TEXT NOT NULL PRIMARY KEY CHECK (snapshot_id <> ''),
    generation BIGINT NOT NULL CHECK (generation >= 0),
    taken_usec BIGINT NOT NULL,
    board TEXT NOT NULL CHECK (length(board) > 0)
);
CREATE TABLE fleet_decisions (
    decision_id TEXT NOT NULL PRIMARY KEY CHECK (decision_id <> ''),
    snapshot_id TEXT NOT NULL UNIQUE,
    decided_usec BIGINT NOT NULL,
    actions TEXT NOT NULL CHECK (length(actions) > 0)
);
CREATE TABLE fleet_decision_targets (
    decision_id TEXT NOT NULL,
    request_id TEXT NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    sequence BIGINT NOT NULL CHECK (sequence >= 0),
    latency_usec BIGINT NOT NULL CHECK (latency_usec >= 0),
    ruling_id TEXT,
    PRIMARY KEY (decision_id, request_id),
    UNIQUE (request_id, revision)
);
CREATE TABLE fleet_reasons (
    reason_id TEXT NOT NULL PRIMARY KEY CHECK (reason_id <> ''),
    lane TEXT NOT NULL CHECK (lane IN ('arrival', 'distress')),
    incident_id TEXT NOT NULL CHECK (incident_id <> ''),
    raised_usec BIGINT NOT NULL,
    due_usec BIGINT NOT NULL,
    detail TEXT NOT NULL CHECK (length(detail) > 0),
    acknowledged_by TEXT
);
CREATE INDEX fleet_due ON fleet_reasons(due_usec, reason_id) WHERE acknowledged_by IS NULL;
CREATE TABLE fleet_warden_holds (
    hold_id TEXT NOT NULL PRIMARY KEY CHECK (hold_id <> ''),
    decision_id TEXT NOT NULL,
    scope TEXT NOT NULL CHECK (length(scope) > 0),
    reason TEXT NOT NULL CHECK (length(reason) > 0),
    look_id TEXT NOT NULL,
    lifted_by TEXT
);
CREATE TABLE fleet_attempt_fences (
    attempt_id TEXT NOT NULL PRIMARY KEY,
    request_id TEXT NOT NULL,
    claim_id TEXT NOT NULL UNIQUE CHECK (claim_id <> ''),
    cause TEXT NOT NULL CHECK (cause <> ''),
    claimed_usec BIGINT NOT NULL,
    result_id TEXT UNIQUE,
    reoffered_revision BIGINT CHECK (reoffered_revision IS NULL OR (reoffered_revision > 0 AND result_id IS NOT NULL))
);
CREATE TABLE signal_requests (
    request_id TEXT NOT NULL PRIMARY KEY CHECK (request_id <> ''),
    project TEXT NOT NULL CHECK (project <> ''),
    requester TEXT NOT NULL CHECK (requester <> ''),
    workload TEXT NOT NULL CHECK (workload <> ''),
    environment TEXT NOT NULL CHECK (environment <> ''),
    arrived_usec BIGINT NOT NULL,
    request_pb BYTEA NOT NULL CHECK (length(request_pb) > 0)
);
CREATE INDEX signal_requester ON signal_requests(project, requester, arrived_usec, request_id);
CREATE INDEX signal_comparable ON signal_requests(project, workload, environment, arrived_usec, request_id);
CREATE TABLE signal_work_keys (
    repository TEXT NOT NULL CHECK (repository <> ''),
    work_kind BIGINT NOT NULL CHECK (work_kind > 0),
    work_id TEXT NOT NULL CHECK (work_id <> ''),
    request_id TEXT NOT NULL,
    PRIMARY KEY (repository, work_kind, work_id)
);
CREATE INDEX signal_keys_by_request ON signal_work_keys(request_id);
CREATE TABLE signal_attempts (
    source_ordinal BIGINT NOT NULL UNIQUE DEFAULT orrery_internal.next_cursor('signal_attempts'),
    attempt_id TEXT NOT NULL PRIMARY KEY CHECK (attempt_id <> ''),
    request_id TEXT NOT NULL,
    attempt_no BIGINT NOT NULL CHECK (attempt_no > 0),
    grant_id TEXT CHECK (grant_id <> ''),
    started_usec BIGINT NOT NULL,
    completed_usec BIGINT,
    feedback_pb BYTEA CHECK (length(feedback_pb) > 0),
    CHECK ((completed_usec IS NULL) = (feedback_pb IS NULL)),
    UNIQUE (request_id, attempt_no)
);
CREATE INDEX signal_by_grant ON signal_attempts(grant_id, attempt_id);
CREATE TABLE signal_samples (
    sample_id TEXT NOT NULL PRIMARY KEY CHECK (sample_id <> ''),
    machine_id TEXT NOT NULL CHECK (machine_id <> ''),
    incarnation TEXT NOT NULL CHECK (incarnation <> ''),
    boot_id TEXT,
    source TEXT NOT NULL CHECK (source <> ''),
    observed_usec BIGINT,
    received_usec BIGINT NOT NULL,
    health_id BIGINT UNIQUE,
    sample_pb BYTEA CHECK (length(sample_pb) > 0),
    CHECK ((health_id IS NULL) <> (sample_pb IS NULL))
);
CREATE INDEX signal_sample_window ON signal_samples(machine_id, incarnation, received_usec, sample_id);
CREATE INDEX signal_sample_boot ON signal_samples(machine_id, incarnation, boot_id, source, observed_usec, sample_id);
CREATE TABLE process_execution (
    run BIGINT PRIMARY KEY,
    readings_pb BYTEA NOT NULL
);
CREATE TABLE usage_account_revision (
    id BIGINT PRIMARY KEY CHECK (id = 1),
    revision BIGINT NOT NULL
);

CREATE TABLE proof_pins (
    change_id TEXT PRIMARY KEY NOT NULL,
    version BIGINT NOT NULL CHECK (version > 0),
    git_object TEXT NOT NULL CHECK (git_object <> ''),
    sha256 TEXT NOT NULL CHECK (sha256 <> ''),
    pin_json BYTEA NOT NULL CHECK (length(pin_json) > 0)
);
CREATE TABLE proof_writes (
    seq BIGINT PRIMARY KEY DEFAULT orrery_internal.next_cursor('proof_writes'),
    change_id TEXT NOT NULL,
    write_id TEXT NOT NULL CHECK (write_id <> ''),
    digest TEXT NOT NULL CHECK (digest <> ''),
    previous BIGINT NOT NULL CHECK (previous >= 0),
    delivery_snapshot TEXT NOT NULL,
    UNIQUE(change_id, write_id),
    UNIQUE(change_id, previous)
);
CREATE INDEX proof_writes_history ON proof_writes(change_id, seq);
CREATE TABLE proof_records (
    id TEXT PRIMARY KEY NOT NULL CHECK (id <> ''),
    write_seq BIGINT NOT NULL,
    version BIGINT NOT NULL CHECK (version > 0),
    kind TEXT NOT NULL CHECK (kind <> ''),
    request_id TEXT NOT NULL,
    contract TEXT NOT NULL,
    contract_version BIGINT NOT NULL,
    plan BIGINT NOT NULL,
    requirement TEXT NOT NULL,
    record_pb BYTEA NOT NULL CHECK (length(record_pb) > 0)
);
CREATE INDEX proof_records_page ON proof_records(write_seq, id);
CREATE INDEX proof_records_claim ON proof_records(contract, contract_version, plan, requirement, write_seq);
CREATE INDEX proof_records_request ON proof_records(request_id, write_seq);
CREATE TABLE proof_links (
    id TEXT PRIMARY KEY NOT NULL,
    from_id TEXT NOT NULL,
    to_id TEXT NOT NULL,
    relation TEXT NOT NULL CHECK (relation <> ''),
    CHECK (from_id <> to_id),
    UNIQUE(from_id, relation, to_id)
);
CREATE INDEX proof_links_reverse ON proof_links(to_id, relation, from_id);
CREATE TABLE proof_outputs (
    observation_id TEXT NOT NULL,
    run TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind <> ''),
    name TEXT NOT NULL,
    PRIMARY KEY (observation_id, run, kind, name)
);
CREATE INDEX proof_outputs_run ON proof_outputs(run, name, kind);

CREATE TABLE proof_runs (
    work_id TEXT NOT NULL CHECK (work_id <> ''),
    generation BIGINT NOT NULL CHECK (generation > 0),
    isolation TEXT NOT NULL CHECK (isolation <> ''),
    reservation TEXT NOT NULL CHECK (reservation <> ''),
    source_id TEXT NOT NULL,
    manifest_id TEXT NOT NULL,
    attempt_id TEXT UNIQUE,
    warden_request TEXT UNIQUE,
    warden_work TEXT,
    warden_attempt TEXT,
    run TEXT UNIQUE,
    state TEXT NOT NULL CHECK (state IN ('reserved','running','retired')),
    PRIMARY KEY (work_id, generation)
);
-- The canonical reservation embeds the build manifest and may span megabytes.
-- The database encoding is fixed at UTF8. Always confirm the original text on lookup.
CREATE FUNCTION orrery_internal.reservation_hash(value TEXT) RETURNS BYTEA
LANGUAGE SQL IMMUTABLE STRICT PARALLEL SAFE AS $$
    SELECT sha256(convert_to(value,'UTF8'))
$$;
CREATE UNIQUE INDEX proof_runs_live ON proof_runs(isolation, orrery_internal.reservation_hash(reservation)) WHERE state <> 'retired';
CREATE UNIQUE INDEX proof_runs_owner ON proof_runs(work_id) WHERE state <> 'retired';

CREATE TABLE proof_run_members (
    work_id TEXT NOT NULL,
    generation BIGINT NOT NULL,
    member TEXT NOT NULL CHECK (member <> ''),
    PRIMARY KEY (work_id, generation, member)
);
CREATE TABLE proof_run_consumers (
    work_id TEXT NOT NULL,
    generation BIGINT NOT NULL,
    member TEXT NOT NULL,
    consumer_key BYTEA NOT NULL CHECK (length(consumer_key) > 0),
    request_record TEXT NOT NULL,
    detached BIGINT NOT NULL DEFAULT 0 CHECK (detached IN (0,1)),
    PRIMARY KEY (work_id, generation, member, consumer_key)
);
CREATE TABLE proof_run_events (
    event_id TEXT PRIMARY KEY NOT NULL CHECK (event_id <> ''),
    work_id TEXT NOT NULL,
    generation BIGINT NOT NULL,
    write_seq BIGINT NOT NULL
);
CREATE TABLE proof_run_results (
    work_id TEXT NOT NULL,
    generation BIGINT NOT NULL,
    member TEXT NOT NULL,
    observation_id TEXT NOT NULL,
    PRIMARY KEY (work_id, generation, member, observation_id)
);
CREATE TABLE proof_placements (
    work_id TEXT NOT NULL,
    generation BIGINT NOT NULL,
    capture TEXT NOT NULL UNIQUE,
    checkpoint BYTEA NOT NULL,
    PRIMARY KEY (work_id, generation)
);
CREATE INDEX command_runs_caller ON command_runs(caller, id);
CREATE TABLE proof_activations (
    activation_key TEXT PRIMARY KEY NOT NULL CHECK (activation_key <> ''),
    change_id TEXT NOT NULL,
    candidate TEXT NOT NULL CHECK (candidate <> ''),
    identity_json BYTEA NOT NULL CHECK (length(identity_json) > 0),
    provisional BIGINT NOT NULL CHECK (provisional IN (0,1)),
    retired_reason TEXT CHECK (retired_reason <> '')
);
CREATE INDEX proof_activation_change ON proof_activations(change_id, candidate);
CREATE TABLE proof_stage_progress (
    stage_key TEXT NOT NULL CHECK (stage_key <> ''),
    activation_key TEXT NOT NULL,
    stage TEXT NOT NULL CHECK (stage <> ''),
    gate TEXT NOT NULL,
    obligation TEXT NOT NULL CHECK (obligation <> ''),
    revision BIGINT NOT NULL CHECK (revision > 0),
    disposition TEXT NOT NULL CHECK (disposition IN
        ('requested','outstanding','inapplicable','superseded','settled')),
    explanation TEXT NOT NULL,
    request_id TEXT,
    decision_id TEXT,
    application_id TEXT,
    verdict_id TEXT,
    revalidation_id TEXT,
    CHECK (disposition <> 'inapplicable' OR (length(trim(explanation)) > 0 AND decision_id IS NOT NULL)),
    CHECK (disposition <> 'settled' OR
        (request_id IS NOT NULL AND application_id IS NOT NULL AND verdict_id IS NOT NULL)),
    PRIMARY KEY (stage_key, obligation, revision)
);
CREATE TABLE build_blockages (
    change_id TEXT NOT NULL,
    task BIGINT NOT NULL,
    position TEXT NOT NULL,
    episode TEXT NOT NULL,
    problem TEXT NOT NULL,
    since BIGINT NOT NULL,
    observed BIGINT NOT NULL,
    attention TEXT NOT NULL DEFAULT '',
    PRIMARY KEY(change_id,task)
);

CREATE INDEX proof_runs_recovery ON proof_runs(
    isolation, (COALESCE(reservation::json #>> '{stage}','')),
    (reservation::json #>> '{freshness}')
);
CREATE INDEX proof_run_events_generation ON proof_run_events(work_id, generation, write_seq);
CREATE INDEX host_inbox_host_kind_id ON host_inbox (host, kind, id);
CREATE INDEX host_inbox_host_kind_follow_untaken ON host_inbox (host, kind, follow)
    WHERE taken IS NULL AND settled IS NULL;
CREATE UNIQUE INDEX command_live_action ON command_runs(action)
    WHERE action <> '' AND state <> 'ended' AND fenced = 0;
CREATE INDEX command_subscribers ON command_runs(producer) WHERE producer IS NOT NULL;
CREATE UNIQUE INDEX node_live_sample ON epic_node_checks(sample_key)
    WHERE state='running' AND sample='' AND sample_key<>'';
CREATE INDEX node_sample_readers ON epic_node_checks(sample) WHERE sample<>'';
CREATE INDEX node_sample_history ON epic_node_checks(sample_key,created,id) WHERE sample_key<>'';
-- Fresh database seeds
INSERT INTO "pending_notice_ids" ("id", "high") VALUES (1,0);
INSERT INTO "fleet_ruling_head" ("singleton", "generation") VALUES (1,0);
INSERT INTO "usage_account_revision" ("id", "revision") VALUES (1,1);

-- Install triggers
CREATE FUNCTION orrery_internal.epic_decisions_no_update() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'epic decisions are append-only';
    RETURN NEW;
END
$$;
CREATE TRIGGER epic_decisions_no_update BEFORE UPDATE ON epic_decisions
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.epic_decisions_no_update();

CREATE FUNCTION orrery_internal.epic_decisions_no_delete() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'epic decisions are append-only';
    RETURN OLD;
END
$$;
CREATE TRIGGER epic_decisions_no_delete BEFORE DELETE ON epic_decisions
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.epic_decisions_no_delete();

CREATE FUNCTION orrery_internal.delivery_contract_id() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM delivery_changes WHERE change_id=NEW.id) THEN
        RAISE EXCEPTION 'id belongs to a planned Change; choose a new contract id';
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER delivery_contract_id BEFORE INSERT ON contracts
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.delivery_contract_id();

CREATE FUNCTION orrery_internal.delivery_design_id() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM delivery_changes WHERE change_id=NEW.id) THEN
        RAISE EXCEPTION 'id belongs to a planned Change; choose a new design id';
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER delivery_design_id BEFORE INSERT ON designs
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.delivery_design_id();

CREATE FUNCTION orrery_internal.delivery_bound_design() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM delivery_agreements WHERE design=NEW.design AND contract<>NEW.contract) THEN
        RAISE EXCEPTION 'design already has a delivery agreement; revise its Plan or agreement';
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER delivery_bound_design BEFORE INSERT ON design_contracts
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.delivery_bound_design();

CREATE FUNCTION orrery_internal.delivery_proof_links() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM delivery_changes WHERE change_id = NEW.epic) THEN
        INSERT INTO delivery_proofs (run, contract, version, plan, change_id, task, requirement, target)
            SELECT NEW.id, member.contract, member.version, member.revision, member.change_id,
                   link.task, link.requirement, COALESCE(unit.value ->> 'target', '')
            FROM delivery_changes AS member
            JOIN delivery_plans AS p ON p.contract = member.contract AND p.revision = member.revision
            JOIN LATERAL json_array_elements(orrery_internal.project_json(p.body) -> 'changes') AS unit ON unit.value ->> 'id' = member.change_id
            CROSS JOIN (
                SELECT 0 AS task, id AS requirement FROM epic_requirements WHERE epic = NEW.epic AND id = NEW.item
                UNION
                SELECT task, requirement FROM epic_task_requirements WHERE epic = NEW.epic AND 'T' || task = NEW.item
                UNION
                SELECT task, requirement FROM epic_task_contributes WHERE epic = NEW.epic AND 'T' || task = NEW.item
            ) AS link
            WHERE member.change_id = NEW.epic
              AND member.revision = (SELECT MAX(revision) FROM delivery_plans WHERE contract = member.contract);
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER delivery_proof_links AFTER INSERT ON evidence_runs
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.delivery_proof_links();

CREATE FUNCTION orrery_internal.delivery_judgments_append_only() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'delivery judgments are immutable';
    RETURN NEW;
END
$$;
CREATE TRIGGER delivery_judgments_append_only BEFORE UPDATE ON delivery_judgments
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.delivery_judgments_append_only();

CREATE FUNCTION orrery_internal.delivery_judgments_no_delete() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'delivery judgments are immutable';
    RETURN OLD;
END
$$;
CREATE TRIGGER delivery_judgments_no_delete BEFORE DELETE ON delivery_judgments
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.delivery_judgments_no_delete();

CREATE FUNCTION orrery_internal.delivery_single_agreement() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM delivery_designs WHERE design = NEW.design)
     AND (EXISTS (SELECT 1 FROM design_contracts WHERE design = NEW.design AND contract <> NEW.contract)
       OR EXISTS (SELECT 1 FROM contract_drafts WHERE design = NEW.design AND id <> NEW.contract)) THEN
        RAISE EXCEPTION 'design already has a delivery agreement; revise its Plan or agreement';
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER delivery_single_agreement BEFORE INSERT ON design_contracts
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.delivery_single_agreement();

CREATE FUNCTION orrery_internal.delivery_single_draft() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF NEW.design <> ''
     AND NOT EXISTS (SELECT 1 FROM contract_drafts WHERE design = NEW.design AND id = NEW.id)
     AND (EXISTS (SELECT 1 FROM delivery_agreements WHERE design = NEW.design)
       OR (EXISTS (SELECT 1 FROM delivery_designs WHERE design = NEW.design)
           AND (EXISTS (SELECT 1 FROM design_contracts WHERE design = NEW.design)
             OR EXISTS (SELECT 1 FROM contract_drafts WHERE design = NEW.design)))) THEN
        RAISE EXCEPTION 'design already has a delivery agreement; revise its Plan or agreement';
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER delivery_single_draft BEFORE INSERT ON contract_drafts
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.delivery_single_draft();

CREATE FUNCTION orrery_internal.fleet_capacity_head() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF NEW.revision <> 1 + coalesce((SELECT max(revision) FROM fleet_capacity_entries WHERE slot = NEW.slot), 0) THEN
        RAISE EXCEPTION 'stale fleet capacity head';
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER fleet_capacity_head BEFORE INSERT ON fleet_capacity_entries
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.fleet_capacity_head();

CREATE FUNCTION orrery_internal.fleet_capacity_no_update() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable fleet capacity entry';
    RETURN NEW;
END
$$;
CREATE TRIGGER fleet_capacity_no_update BEFORE UPDATE ON fleet_capacity_entries
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.fleet_capacity_no_update();

CREATE FUNCTION orrery_internal.fleet_capacity_no_delete() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable fleet capacity entry';
    RETURN OLD;
END
$$;
CREATE TRIGGER fleet_capacity_no_delete BEFORE DELETE ON fleet_capacity_entries
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.fleet_capacity_no_delete();

CREATE FUNCTION orrery_internal.fleet_capacity_account_no_update() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable fleet capacity account';
    RETURN NEW;
END
$$;
CREATE TRIGGER fleet_capacity_account_no_update BEFORE UPDATE ON fleet_capacity_accounts
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.fleet_capacity_account_no_update();

CREATE FUNCTION orrery_internal.fleet_capacity_account_no_delete() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable fleet capacity account';
    RETURN OLD;
END
$$;
CREATE TRIGGER fleet_capacity_account_no_delete BEFORE DELETE ON fleet_capacity_accounts
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.fleet_capacity_account_no_delete();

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

CREATE FUNCTION orrery_internal.proof_pins_insert() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM proof_pins WHERE change_id = NEW.change_id) THEN
        RAISE EXCEPTION 'proof pin already exists';
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER proof_pins_insert BEFORE INSERT ON proof_pins
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_pins_insert();

CREATE FUNCTION orrery_internal.proof_pins_update() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable proof pin';
    RETURN NEW;
END
$$;
CREATE TRIGGER proof_pins_update BEFORE UPDATE ON proof_pins
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_pins_update();

CREATE FUNCTION orrery_internal.proof_pins_delete() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable proof pin';
    RETURN OLD;
END
$$;
CREATE TRIGGER proof_pins_delete BEFORE DELETE ON proof_pins
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_pins_delete();

CREATE FUNCTION orrery_internal.proof_writes_insert() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF NEW.previous <> COALESCE((SELECT MAX(seq) FROM proof_writes WHERE change_id = NEW.change_id), 0)
      OR EXISTS (SELECT 1 FROM proof_writes WHERE change_id = NEW.change_id AND write_id = NEW.write_id)
      -- An empty imported proof graph can still have a prior high-water mark.
      OR NEW.seq <> COALESCE((SELECT MAX(seq) + 1 FROM proof_writes),
          (SELECT high FROM orrery_internal.stream_heads WHERE stream='proof_writes'), 1) THEN
        RAISE EXCEPTION 'stale or duplicate proof write';
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER proof_writes_insert BEFORE INSERT ON proof_writes
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_writes_insert();

CREATE FUNCTION orrery_internal.proof_writes_update() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable proof write';
    RETURN NEW;
END
$$;
CREATE TRIGGER proof_writes_update BEFORE UPDATE ON proof_writes
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_writes_update();

CREATE FUNCTION orrery_internal.proof_writes_delete() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable proof write';
    RETURN OLD;
END
$$;
CREATE TRIGGER proof_writes_delete BEFORE DELETE ON proof_writes
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_writes_delete();

CREATE FUNCTION orrery_internal.proof_records_insert() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM proof_records WHERE id = NEW.id) THEN
        RAISE EXCEPTION 'proof record already exists';
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER proof_records_insert BEFORE INSERT ON proof_records
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_records_insert();

CREATE FUNCTION orrery_internal.proof_records_update() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable proof record';
    RETURN NEW;
END
$$;
CREATE TRIGGER proof_records_update BEFORE UPDATE ON proof_records
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_records_update();

CREATE FUNCTION orrery_internal.proof_records_delete() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable proof record';
    RETURN OLD;
END
$$;
CREATE TRIGGER proof_records_delete BEFORE DELETE ON proof_records
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_records_delete();

CREATE FUNCTION orrery_internal.proof_links_insert() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM proof_links WHERE id = NEW.id OR
        (from_id = NEW.from_id AND relation = NEW.relation AND to_id = NEW.to_id)) THEN
        RAISE EXCEPTION 'proof link already exists';
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER proof_links_insert BEFORE INSERT ON proof_links
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_links_insert();

CREATE FUNCTION orrery_internal.proof_links_update() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable proof link';
    RETURN NEW;
END
$$;
CREATE TRIGGER proof_links_update BEFORE UPDATE ON proof_links
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_links_update();

CREATE FUNCTION orrery_internal.proof_links_delete() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable proof link';
    RETURN OLD;
END
$$;
CREATE TRIGGER proof_links_delete BEFORE DELETE ON proof_links
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_links_delete();

CREATE FUNCTION orrery_internal.proof_outputs_insert() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM proof_outputs WHERE observation_id = NEW.observation_id
        AND run = NEW.run AND kind = NEW.kind AND name = NEW.name) THEN
        RAISE EXCEPTION 'proof output already exists';
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER proof_outputs_insert BEFORE INSERT ON proof_outputs
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_outputs_insert();

CREATE FUNCTION orrery_internal.proof_outputs_update() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable proof output';
    RETURN NEW;
END
$$;
CREATE TRIGGER proof_outputs_update BEFORE UPDATE ON proof_outputs
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_outputs_update();

CREATE FUNCTION orrery_internal.proof_outputs_delete() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    RAISE EXCEPTION 'immutable proof output';
    RETURN OLD;
END
$$;
CREATE TRIGGER proof_outputs_delete BEFORE DELETE ON proof_outputs
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_outputs_delete();

CREATE FUNCTION orrery_internal.proof_runs_generation() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF NEW.generation <> COALESCE((SELECT max(generation) FROM proof_runs WHERE work_id = NEW.work_id), 0) + 1 THEN
        RAISE EXCEPTION 'invalid proof generation';
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER proof_runs_generation BEFORE INSERT ON proof_runs
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_runs_generation();

CREATE FUNCTION orrery_internal.proof_runs_identity() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF OLD.work_id <> NEW.work_id OR OLD.generation <> NEW.generation
        OR OLD.isolation <> NEW.isolation OR OLD.reservation <> NEW.reservation
        OR OLD.source_id <> NEW.source_id OR OLD.manifest_id <> NEW.manifest_id
        OR (OLD.attempt_id IS NOT NULL AND OLD.attempt_id IS DISTINCT FROM NEW.attempt_id)
        OR OLD.state = 'retired' OR (OLD.state = 'running' AND NEW.state = 'reserved') THEN
        RAISE EXCEPTION 'immutable proof run identity';
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER proof_runs_identity BEFORE UPDATE ON proof_runs
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.proof_runs_identity();

CREATE FUNCTION orrery_internal.build_block_moved() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    IF OLD.status <> NEW.status OR OLD.stage <> NEW.stage OR OLD.base <> NEW.base
      OR OLD.generation <> NEW.generation OR OLD.proof_pos <> NEW.proof_pos
      OR OLD.revision <> NEW.revision OR OLD.held <> NEW.held THEN
        DELETE FROM build_blockages WHERE change_id=NEW.epic AND task=NEW.seq;
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER build_block_moved AFTER UPDATE ON epic_tasks
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.build_block_moved();

CREATE FUNCTION orrery_internal.build_block_resolved() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
    UPDATE epic_triggers SET state='consumed'
        WHERE epic=OLD.change_id AND id=OLD.episode AND state='pending'
          AND NOT EXISTS (SELECT 1 FROM build_blockages WHERE change_id=OLD.change_id AND episode=OLD.episode);
    RETURN OLD;
END
$$;
CREATE TRIGGER build_block_resolved AFTER DELETE ON build_blockages
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.build_block_resolved();
