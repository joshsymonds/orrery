-- Run with psql as the owner on a dedicated, offline Orrery database.
-- Both login roles must already exist. Neither role owns controller objects.
\set ON_ERROR_STOP on
BEGIN;
REVOKE ALL ON DATABASE :"DBNAME" FROM PUBLIC;
GRANT CONNECT ON DATABASE :"DBNAME" TO :"reader", :"writer";
GRANT TEMPORARY ON DATABASE :"DBNAME" TO :"writer";

REVOKE CREATE ON SCHEMA public FROM PUBLIC;
REVOKE ALL ON SCHEMA orrery_internal FROM PUBLIC;
GRANT USAGE ON SCHEMA public, orrery_internal TO :"reader", :"writer";
REVOKE ALL ON ALL TABLES IN SCHEMA public, orrery_internal FROM PUBLIC;
REVOKE EXECUTE ON ALL FUNCTIONS IN SCHEMA orrery_internal FROM PUBLIC;

GRANT SELECT ON ALL TABLES IN SCHEMA public TO :"reader", :"writer";
GRANT SELECT ON orrery_internal.controller_schema TO :"reader", :"writer";
GRANT EXECUTE ON FUNCTION orrery_internal.reservation_hash(text), orrery_internal.project_json(text) TO :"reader", :"writer";

GRANT INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO :"writer";
GRANT SELECT, INSERT, DELETE ON orrery_internal.commit_tokens TO :"writer";
GRANT SELECT, INSERT, UPDATE ON orrery_internal.stream_heads TO :"writer";
GRANT EXECUTE ON FUNCTION
    orrery_internal.begin_write(text),
    orrery_internal.require_finish(),
    orrery_internal.finish_write(),
    orrery_internal.collect_changes(),
    orrery_internal.lock_streams(text[]),
    orrery_internal.next_cursor(text)
TO :"writer";
COMMIT;
