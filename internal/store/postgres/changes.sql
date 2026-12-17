-- Install after import, before handing the database to a controller writer.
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
    -- Only the three independent transactions can omit any advisory locks.
    -- Catch accidental cross-domain writes here, including indirect writes.
    IF scope = 'all'
        OR (scope = 'receipt' AND TG_OP = 'INSERT' AND TG_TABLE_NAME = 'client_messages')
        OR (scope = 'prompt' AND (
            (TG_OP = 'INSERT' AND TG_TABLE_NAME IN ('events','prompt_states'))
            OR (TG_OP = 'UPDATE' AND TG_TABLE_NAME = 'sessions')))
        OR (scope = 'proof' AND TG_TABLE_NAME = 'delivery_attention' AND TG_OP IN ('INSERT','UPDATE'))
        OR (scope = 'proof' AND TG_OP = 'INSERT' AND TG_TABLE_NAME IN
            ('proof_writes','proof_records','proof_links','proof_outputs')) THEN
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

CREATE FUNCTION orrery_internal.begin_write(scope TEXT DEFAULT 'all') RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('orrery.writing', true) = 'on' THEN
        RAISE EXCEPTION 'nested store write';
    END IF;
    -- Acquire independent locks in dependency order. A general writer that is
    -- waiting on a proof has not requested the receipt or prompt locks yet.
    IF scope IS NULL OR scope NOT IN ('all','proof','prompt','receipt') THEN
        RAISE EXCEPTION 'unknown store write scope';
    END IF;
    IF scope IN ('all','proof') THEN
        PERFORM pg_advisory_xact_lock(1);
    END IF;
    IF scope IN ('all','prompt') THEN
        PERFORM pg_advisory_xact_lock(2);
    END IF;
    IF scope IN ('all','receipt') THEN
        PERFORM pg_advisory_xact_lock(3);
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
-- without serializing a potentially large session, transcript or evidence row.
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
    CASE TG_ARGV[1]
        WHEN 'epic' THEN key_value := changed.epic;
        WHEN 'id' THEN key_value := changed.id;
        WHEN 'run' THEN key_value := changed.run;
        WHEN 'session_id' THEN key_value := changed.session_id;
        WHEN 'session' THEN key_value := changed.session;
        WHEN 'caller' THEN key_value := changed.caller;
        WHEN 'design' THEN key_value := changed.design;
    END CASE;
    IF TG_TABLE_NAME = 'events' THEN
        event_seq := NEW.seq;
    END IF;
    IF key_value <> '' OR event_seq <> 0 THEN
        IF current_setting('orrery.changed') = 'none' THEN
            IF to_regclass('pg_temp.orrery_changes') IS NULL THEN
                CREATE TEMP TABLE orrery_changes (
                    kind TEXT NOT NULL,
                    id TEXT NOT NULL,
                    seq BIGINT NOT NULL,
                    PRIMARY KEY (kind, id)
                ) ON COMMIT DELETE ROWS;
            END IF;
            PERFORM set_config('orrery.changed', TG_ARGV[0], true);
        ELSIF TG_ARGV[0] <> 'session' THEN
            PERFORM set_config('orrery.changed', TG_ARGV[0], true);
        END IF;
        INSERT INTO pg_temp.orrery_changes AS seen (kind, id, seq)
        VALUES (TG_ARGV[0], key_value, event_seq)
        ON CONFLICT (kind, id) DO UPDATE SET seq = excluded.seq
            WHERE excluded.seq > seen.seq;
    END IF;
    RETURN NULL;
END
$$;

-- The epic column convention includes tables added by later migrations.
-- Re-run this installation function from a migration that adds such a table.
CREATE FUNCTION orrery_internal.install_epic_triggers() RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    target TEXT;
BEGIN
    FOR target IN
        SELECT c.table_name
        FROM information_schema.columns AS c
        JOIN information_schema.tables AS t USING (table_schema, table_name)
        WHERE c.table_schema = 'public' AND t.table_type = 'BASE TABLE'
          AND c.column_name = 'epic' AND c.table_name NOT IN
          ('epic_revisions', 'pending_notices', 'pushed_epic_notices',
           'steps', 'epic_host_calls', 'failure_occurrences')
    LOOP
        EXECUTE format($trigger$
            CREATE OR REPLACE TRIGGER capture_epic AFTER INSERT OR UPDATE OR DELETE ON public.%I
            FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('epic','epic')
        $trigger$, target);
    END LOOP;
END
$$;
SELECT orrery_internal.install_epic_triggers();

CREATE TRIGGER capture_epic AFTER INSERT OR UPDATE OR DELETE ON epics
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('epic','id');
CREATE TRIGGER capture_epic AFTER INSERT OR UPDATE OR DELETE ON evidence_artifacts
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('run','run');
CREATE TRIGGER capture_session AFTER INSERT ON events
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('session','session_id');
CREATE TRIGGER capture_session AFTER INSERT OR UPDATE OR DELETE ON engine_text
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('session','session_id');
CREATE TRIGGER capture_session AFTER INSERT OR UPDATE OR DELETE ON caller_events
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('session','session');
CREATE TRIGGER capture_session AFTER INSERT OR UPDATE OR DELETE ON put_off_questions
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('session','session_id');
CREATE TRIGGER capture_session AFTER INSERT OR UPDATE OR DELETE ON prompt_states
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('session','session_id');
CREATE TRIGGER capture_session AFTER INSERT OR UPDATE ON steps
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('session','caller');
CREATE TRIGGER capture_session AFTER INSERT OR UPDATE ON epic_sessions
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('session','session');
CREATE TRIGGER capture_session AFTER UPDATE ON design_steps
    FOR EACH ROW EXECUTE FUNCTION orrery_internal.capture_change('design','design');

-- Call in the writing transaction. Publish this result only after COMMIT has
-- succeeded and the database connection is available again.
CREATE FUNCTION orrery_internal.collect_changes() RETURNS JSONB LANGUAGE plpgsql AS $$
DECLARE
    result JSONB;
BEGIN
    IF current_setting('orrery.writing', true) IS DISTINCT FROM 'on' THEN
        RAISE EXCEPTION 'no active store write';
    END IF;
    -- Skip the change table and revision queries when only the marker was written.
    IF current_setting('orrery.changed') = 'none' THEN
        RETURN '{"epics":[],"sessions":[],"seq":0}'::jsonb;
    END IF;
    IF current_setting('orrery.changed') = 'session' THEN
        SELECT jsonb_build_object(
            'epics', '[]'::jsonb,
            'sessions', COALESCE(jsonb_agg(id ORDER BY id) FILTER (WHERE id <> ''), '[]'::jsonb),
            'seq', COALESCE(max(seq), 0)
        ) INTO result FROM pg_temp.orrery_changes;
        DELETE FROM pg_temp.orrery_changes;
        RETURN result;
    END IF;
    WITH moved AS (
        SELECT id FROM pg_temp.orrery_changes WHERE kind = 'epic'
        UNION
        SELECT r.epic FROM pg_temp.orrery_changes c
        JOIN public.evidence_runs r ON r.id = c.id WHERE c.kind = 'run'
    ), bumped AS (
        INSERT INTO public.epic_revisions AS rev (epic, revision)
        SELECT id, 1 FROM moved ORDER BY id
        ON CONFLICT (epic) DO UPDATE SET revision = rev.revision + 1
        RETURNING epic
    ), affected AS (
        SELECT id FROM pg_temp.orrery_changes WHERE kind = 'session'
        UNION
        SELECT s.id FROM bumped b JOIN public.epics e ON e.id = b.epic
        JOIN public.sessions s ON s.id = e.steerer
        UNION
        SELECT COALESCE(
            (SELECT d.session FROM public.design_conversations d
             WHERE d.design = c.id ORDER BY d.seq DESC LIMIT 1),
            (SELECT d.conversation FROM public.designs d WHERE d.id = c.id),
            (SELECT v.writer FROM public.contract_versions v WHERE v.contract = c.id AND v.version = 1
             AND NOT EXISTS (SELECT 1 FROM public.design_contracts m WHERE m.contract = v.contract))
        ) FROM pg_temp.orrery_changes c WHERE c.kind = 'design'
    )
    SELECT jsonb_build_object(
        'epics', COALESCE((SELECT jsonb_agg(epic ORDER BY epic) FROM bumped), '[]'::jsonb),
        'sessions', COALESCE((SELECT jsonb_agg(id ORDER BY id) FROM affected WHERE id <> ''), '[]'::jsonb),
        'seq', COALESCE((SELECT max(seq) FROM pg_temp.orrery_changes), 0)
    ) INTO result;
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
