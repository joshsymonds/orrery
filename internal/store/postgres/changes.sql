-- Install after the baseline, before handing the database to a controller writer.
-- The connection keeps the empty table. Its contents and the armed flag live
-- only in the write transaction and disappear on rollback.
-- All ordinary table writes pass through the wrapper. A deferred guard on a
-- private marker also prevents a caller from committing an unfinished write.
CREATE FUNCTION orrery_internal.require_finish() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_temp.orrery_pending) THEN
        RAISE EXCEPTION 'unfinished store write';
    END IF;
    RETURN NULL;
END
$$;

CREATE FUNCTION orrery_internal.require_write() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    scope TEXT := current_setting('orrery.scope', true);
BEGIN
    IF current_setting('orrery.writing', true) IS DISTINCT FROM 'on' THEN
        RAISE EXCEPTION '% written outside a store write', TG_TABLE_NAME;
    END IF;
    -- Only the two independent transactions can omit any advisory locks.
    -- Catch accidental cross-domain writes here, including indirect writes.
    IF scope = 'all'
        OR (scope = 'receipt' AND TG_OP = 'INSERT' AND TG_TABLE_NAME = 'client_messages')
        OR (scope = 'prompt' AND (
            (TG_OP = 'INSERT' AND TG_TABLE_NAME IN ('events','prompt_states'))
            OR (TG_OP = 'UPDATE' AND TG_TABLE_NAME = 'sessions'))) THEN
        RETURN NULL;
    END IF;
    RAISE EXCEPTION '% on % outside write scope %', TG_OP, TG_TABLE_NAME, scope;
END
$$;

CREATE FUNCTION orrery_internal.install_write_guards() RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    target TEXT;
BEGIN
    FOR target IN SELECT tablename FROM pg_tables WHERE schemaname = 'public' LOOP
        EXECUTE format($trigger$
            CREATE OR REPLACE TRIGGER guard_store_write
            BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON public.%I
            FOR EACH STATEMENT EXECUTE FUNCTION orrery_internal.require_write()
        $trigger$, target);
    END LOOP;
END
$$;
SELECT orrery_internal.install_write_guards();

-- A Design's record outlives its mandate. Each write follows the version it
-- read, no write reopens a closed record, and none removes one.
CREATE FUNCTION orrery_internal.guard_delivery() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        RAISE EXCEPTION 'delivery record % cannot be deleted', OLD.id;
    END IF;
    IF TG_OP = 'INSERT' THEN
        IF NEW.version <> 1 THEN
            RAISE EXCEPTION 'delivery version of a new record must be 1, got %', NEW.version;
        END IF;
        RETURN NEW;
    END IF;
    IF NEW.id <> OLD.id OR NEW.version <> OLD.version + 1 THEN
        RAISE EXCEPTION 'delivery version % of % cannot follow version % of %',
            NEW.version, NEW.id, OLD.version, OLD.id;
    END IF;
    IF OLD.closed AND NOT NEW.closed THEN
        RAISE EXCEPTION 'closed delivery % cannot reopen', OLD.id;
    END IF;
    RETURN NEW;
END
$$;
CREATE TRIGGER guard_delivery BEFORE INSERT OR UPDATE OR DELETE ON deliveries
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.guard_delivery();

CREATE FUNCTION orrery_internal.begin_write(scope TEXT DEFAULT 'all') RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('orrery.writing', true) = 'on' THEN
        RAISE EXCEPTION 'nested store write';
    END IF;
    -- Acquire independent locks in one order.
    IF scope IS NULL OR scope NOT IN ('all','prompt','receipt') THEN
        RAISE EXCEPTION 'unknown store write scope';
    END IF;
    IF scope IN ('all','prompt') THEN
        PERFORM pg_advisory_xact_lock(1);
    END IF;
    IF scope IN ('all','receipt') THEN
        PERFORM pg_advisory_xact_lock(2);
    END IF;
    IF to_regclass('pg_temp.orrery_pending') IS NULL THEN
        -- A regular DELETE alone leaves dead tuples behind on a busy backend.
        -- PostgreSQL fires the deferred check before truncating this table.
        CREATE TEMP TABLE orrery_pending (active BOOLEAN PRIMARY KEY) ON COMMIT DELETE ROWS;
        CREATE CONSTRAINT TRIGGER check_store_write AFTER INSERT ON pg_temp.orrery_pending
            DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
            EXECUTE FUNCTION orrery_internal.require_finish();
    END IF;
    INSERT INTO pg_temp.orrery_pending VALUES (TRUE);
    PERFORM set_config('orrery.scope', scope, true);
    PERFORM set_config('orrery.writing', 'on', true);
    PERFORM set_config('orrery.changed', 'none', true);
END
$$;

-- AFTER avoids recording skipped ON CONFLICT rows. Read only the key field,
-- without serializing a potentially large session or transcript row.
CREATE FUNCTION orrery_internal.capture_change() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    changed RECORD;
    key_value TEXT;
    event_seq BIGINT := 0;
BEGIN
    IF current_setting('orrery.writing', true) IS DISTINCT FROM 'on' THEN
        RAISE EXCEPTION '% written outside a store write', TG_TABLE_NAME;
    END IF;
    IF TG_OP = 'DELETE' THEN
        changed := OLD;
    ELSE
        changed := NEW;
    END IF;
    CASE TG_ARGV[0]
        WHEN 'session_id' THEN key_value := changed.session_id;
        WHEN 'session' THEN key_value := changed.session;
        WHEN 'caller' THEN key_value := changed.caller;
    END CASE;
    IF TG_TABLE_NAME = 'events' THEN
        event_seq := NEW.seq;
    END IF;
    IF key_value <> '' OR event_seq <> 0 THEN
        IF current_setting('orrery.changed') = 'none' THEN
            IF to_regclass('pg_temp.orrery_changes') IS NULL THEN
                CREATE TEMP TABLE orrery_changes (
                    id TEXT PRIMARY KEY,
                    seq BIGINT NOT NULL
                ) ON COMMIT DELETE ROWS;
            END IF;
            PERFORM set_config('orrery.changed', 'session', true);
        END IF;
        INSERT INTO pg_temp.orrery_changes AS seen (id, seq)
        VALUES (key_value, event_seq)
        ON CONFLICT (id) DO UPDATE SET seq = excluded.seq
            WHERE excluded.seq > seen.seq;
    END IF;
    RETURN NULL;
END
$$;

CREATE TRIGGER capture_session AFTER INSERT ON events
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('session_id');
CREATE TRIGGER capture_session AFTER INSERT OR UPDATE OR DELETE ON engine_text
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('session_id');
CREATE TRIGGER capture_session AFTER INSERT OR UPDATE OR DELETE ON caller_events
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('session');
CREATE TRIGGER capture_session AFTER INSERT OR UPDATE OR DELETE ON put_off_questions
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('session_id');
CREATE TRIGGER capture_session AFTER INSERT OR UPDATE OR DELETE ON prompt_states
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('session_id');
CREATE TRIGGER capture_session AFTER INSERT OR UPDATE ON steps
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('caller');

-- Call in the writing transaction. Publish this result only after COMMIT has
-- succeeded and the database connection is available again.
CREATE FUNCTION orrery_internal.collect_changes() RETURNS JSONB LANGUAGE plpgsql AS $$
DECLARE
    result JSONB;
BEGIN
    IF current_setting('orrery.writing', true) IS DISTINCT FROM 'on' THEN
        RAISE EXCEPTION 'no active store write';
    END IF;
    -- Skip the change table when only the marker was written.
    IF current_setting('orrery.changed') = 'none' THEN
        RETURN '{"sessions":[],"seq":0}'::jsonb;
    END IF;
    SELECT jsonb_build_object(
        'sessions', COALESCE(jsonb_agg(id ORDER BY id) FILTER (WHERE id <> ''), '[]'::jsonb),
        'seq', COALESCE(max(seq), 0)
    ) INTO result FROM pg_temp.orrery_changes;
    DELETE FROM pg_temp.orrery_changes;
    RETURN result;
END
$$;

CREATE FUNCTION orrery_internal.finish_write() RETURNS JSONB LANGUAGE plpgsql AS $$
DECLARE
    result JSONB;
BEGIN
    result := orrery_internal.collect_changes();
    DELETE FROM pg_temp.orrery_pending;
    PERFORM set_config('orrery.writing', 'off', true);
    RETURN result;
END
$$;
