-- +goose Up
-- A closed Goal window only needs turns dispatched through its last end.
CREATE INDEX llm_turn_dispatch ON llm_events(session_id,dispatch_ms,ended_ms,turn_id)
    WHERE kind='turn' AND dispatch_ms IS NOT NULL;

-- +goose Down
DROP INDEX llm_turn_dispatch;
