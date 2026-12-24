-- +goose Up
-- Only execution metadata. Never store messages, tool payloads or error text.
CREATE TABLE llm_sessions (
    session_id TEXT PRIMARY KEY,
    step_id TEXT, parent_id TEXT, role TEXT, step_outcome TEXT, step_stage TEXT,
    harness TEXT, model TEXT, effort TEXT, resolved TEXT
);
CREATE TABLE llm_bindings (
    thread TEXT NOT NULL, session_id TEXT NOT NULL,
    PRIMARY KEY(thread,session_id)
);
CREATE TABLE llm_events (
    id INTEGER PRIMARY KEY,
    request_id INTEGER UNIQUE REFERENCES requests(id),
    kind TEXT NOT NULL,
    session_id TEXT, turn_id TEXT, provider_turn TEXT, ref TEXT, parent_ref TEXT, retry_of INTEGER,
    provider TEXT, harness TEXT, model TEXT, effort TEXT, billing TEXT,
    observed_ms INTEGER, started_ms INTEGER, dispatch_ms INTEGER, first_ms INTEGER, ended_ms INTEGER,
    http_status INTEGER, reasoning_tokens INTEGER, superseded_by TEXT,
    cumulative_input INTEGER, cumulative_read INTEGER, cumulative_output INTEGER, cumulative_reasoning INTEGER,
    reported_input INTEGER, reported_output INTEGER, reported_read INTEGER, reported_write INTEGER,
    reported_ms INTEGER, reported_api_ms INTEGER, reported_model TEXT, report_uuid TEXT,
    missing_input INTEGER, missing_output INTEGER, missing_read INTEGER, missing_write INTEGER,
    usage_state TEXT NOT NULL DEFAULT 'missing',
    outcome TEXT NOT NULL DEFAULT 'open', failure TEXT NOT NULL DEFAULT '',
    UNIQUE(session_id,kind,ref)
);
CREATE INDEX llm_open ON llm_events(session_id,kind) WHERE outcome='open';
CREATE INDEX llm_by_turn ON llm_events(session_id,turn_id,kind);
CREATE INDEX llm_time ON llm_events(observed_ms);

-- A bounded, transactional rollup for scrapes. No session-derived labels.
CREATE TABLE llm_counts (
    kind TEXT NOT NULL, outcome TEXT NOT NULL, usage_state TEXT NOT NULL,
    observations INTEGER NOT NULL, milliseconds INTEGER NOT NULL,
    PRIMARY KEY(kind,outcome,usage_state)
);
CREATE TABLE llm_failures (
    operation TEXT PRIMARY KEY, failures INTEGER NOT NULL, last_ms INTEGER NOT NULL
);
-- +goose StatementBegin
CREATE TRIGGER llm_insert AFTER INSERT ON llm_events WHEN NEW.outcome <> 'open'
BEGIN
    INSERT INTO llm_counts VALUES(NEW.kind,NEW.outcome,NEW.usage_state,1,max(0,coalesce(NEW.ended_ms-NEW.started_ms,0)))
    ON CONFLICT DO UPDATE SET observations=observations+1,milliseconds=milliseconds+excluded.milliseconds;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER llm_finish AFTER UPDATE ON llm_events WHEN OLD.outcome='open' AND NEW.outcome <> 'open'
BEGIN
    INSERT INTO llm_counts VALUES(NEW.kind,NEW.outcome,NEW.usage_state,1,max(0,coalesce(NEW.ended_ms-NEW.started_ms,0)))
    ON CONFLICT DO UPDATE SET observations=observations+1,milliseconds=milliseconds+excluded.milliseconds;
END;
-- +goose StatementEnd

-- A thread alone can establish attribution only when unambiguous.
CREATE VIEW llm_trace AS
SELECT e.id,e.request_id,e.kind,coalesce(s.session_id,e.session_id) AS session_id,s.step_id,s.parent_id,
    coalesce(s.role,nullif(r.agent_type,'')) AS role,s.step_outcome,
    CASE WHEN s.step_id IS NOT NULL THEN coalesce(
        (SELECT x.kind FROM llm_events x WHERE x.session_id=s.session_id
         AND x.kind IN ('checks','held','limited') AND x.started_ms<=e.observed_ms
         AND (x.ended_ms IS NULL OR x.ended_ms>e.observed_ms) ORDER BY x.id DESC LIMIT 1),
        CASE WHEN e.kind IN ('launch','context','step','checks','held','limited') THEN e.kind ELSE 'turn' END)
    END AS stage,
    coalesce(e.turn_id, (SELECT min(t.turn_id) FROM llm_events t
        WHERE t.session_id=s.session_id AND t.kind='turn' AND t.dispatch_ms<=e.observed_ms
        AND (t.ended_ms IS NULL OR t.ended_ms>=e.observed_ms) HAVING count(*)=1)) AS turn_id,
    coalesce(c.turn_id,e.provider_turn) AS provider_turn,p.completion_id,e.ref,e.parent_ref,e.retry_of,e.superseded_by,e.reported_ms,e.reported_api_ms,
    coalesce(e.harness,s.harness) AS harness,e.provider,
    coalesce(nullif(r.requested_model,''),e.model,s.model) AS requested_model,
    coalesce(nullif(r.resolved_model,''),nullif(e.reported_model,'')) AS resolved_model,
    coalesce(nullif(r.reasoning_effort,''),e.effort,s.effort) AS effort,
    s.model AS routed_model,s.resolved AS last_session_model,r.pinned_by,r.seat,r.reason,r.agent_id,r.claude_session AS thread,e.billing,
    e.observed_ms,e.started_ms,e.dispatch_ms,e.first_ms,e.ended_ms,e.http_status,e.outcome,e.failure,e.usage_state,
    CASE WHEN e.usage_state!='missing' AND coalesce(e.missing_input,0)=0 THEN coalesce(r.input_tokens,e.reported_input) END AS input_tokens,
    CASE WHEN e.usage_state!='missing' AND coalesce(e.missing_output,0)=0 THEN coalesce(r.output_tokens,e.reported_output) END AS output_tokens,
    CASE WHEN e.usage_state!='missing' AND coalesce(e.missing_read,0)=0 THEN coalesce(r.cache_read_tokens,e.reported_read) END AS cache_read_tokens,
    CASE WHEN e.usage_state!='missing' AND coalesce(e.missing_write,0)=0 THEN coalesce(r.cache_write_tokens,e.reported_write) END AS cache_write_tokens,
    e.cumulative_input,e.cumulative_read,e.cumulative_output,e.cumulative_reasoning,
    e.reasoning_tokens,r.list_cost_nano_usd,r.billed_cost_nano_usd
FROM llm_events e LEFT JOIN requests r ON r.id=e.request_id
LEFT JOIN codex_usage c ON c.request_id=e.request_id
LEFT JOIN provider_completions p ON p.request_id=e.request_id
LEFT JOIN llm_sessions s ON s.session_id=coalesce(e.session_id,
    (SELECT min(b.session_id) FROM llm_bindings b WHERE b.thread=r.claude_session HAVING count(*)=1));

-- Union closed intervals before summing. Use the greatest previous end
-- to handle several short intervals nested in a longer one.
CREATE VIEW llm_elapsed AS
WITH ordered AS (
    SELECT session_id,kind,started_ms,ended_ms,
        max(ended_ms) OVER (PARTITION BY session_id,kind ORDER BY started_ms,id
            ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) AS prior_end
    FROM llm_trace WHERE started_ms IS NOT NULL AND ended_ms>=started_ms AND session_id IS NOT NULL
)
SELECT session_id,kind,sum(max(0,ended_ms-max(started_ms,coalesce(prior_end,started_ms)))) AS elapsed_ms
FROM ordered GROUP BY session_id,kind;

-- +goose Down
DROP VIEW llm_elapsed;
DROP VIEW llm_trace;
DROP TRIGGER llm_finish;
DROP TRIGGER llm_insert;
DROP TABLE llm_counts;
DROP TABLE llm_failures;
DROP TABLE llm_events;
DROP TABLE llm_bindings;
DROP TABLE llm_sessions;
