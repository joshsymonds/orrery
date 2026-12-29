-- Run with psql as the owner on a dedicated, offline Vada database.
-- Both login roles must already exist. Neither role owns controller objects.
\set ON_ERROR_STOP on
BEGIN;
REVOKE ALL ON DATABASE :"DBNAME" FROM PUBLIC;
GRANT CONNECT ON DATABASE :"DBNAME" TO :"reader", :"writer";
GRANT TEMPORARY ON DATABASE :"DBNAME" TO :"writer";

REVOKE CREATE ON SCHEMA public FROM PUBLIC;
REVOKE ALL ON SCHEMA vada_internal FROM PUBLIC;
GRANT USAGE ON SCHEMA public, vada_internal TO :"reader", :"writer";
REVOKE ALL ON ALL TABLES IN SCHEMA public, vada_internal FROM PUBLIC;
REVOKE EXECUTE ON ALL FUNCTIONS IN SCHEMA vada_internal FROM PUBLIC;

GRANT SELECT ON ALL TABLES IN SCHEMA public TO :"reader", :"writer";
GRANT SELECT ON vada_internal.controller_schema TO :"reader", :"writer";
GRANT EXECUTE ON FUNCTION vada_internal.project_json(text), vada_internal.schedule_ended(bytea) TO :"reader", :"writer";

GRANT INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO :"writer";
GRANT SELECT, INSERT, DELETE ON vada_internal.commit_tokens TO :"writer";
GRANT SELECT, INSERT, UPDATE ON vada_internal.stream_heads TO :"writer";
GRANT EXECUTE ON FUNCTION
    vada_internal.begin_write(text),
    vada_internal.require_finish(),
    vada_internal.finish_write(),
    vada_internal.collect_changes(),
    vada_internal.lock_streams(text[]),
    vada_internal.next_cursor(text)
TO :"writer";
COMMIT;
