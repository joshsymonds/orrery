-- Stream one consistent image into sha256sum. Table headers include empty
-- tables, including new ones for which the predecessor had no rows.
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL timezone = 'UTC';
SET LOCAL datestyle = 'ISO, YMD';
SET LOCAL bytea_output = 'hex';
SELECT system_identifier, current_database() FROM pg_control_system();
SELECT format('SELECT %L; COPY (SELECT * FROM %I.%I AS t ORDER BY t::text COLLATE "C") TO STDOUT',
              n.nspname || '.' || c.relname, n.nspname, c.relname)
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind = 'r' AND n.nspname IN ('public','orrery_internal')
ORDER BY n.nspname COLLATE "C", c.relname COLLATE "C"
\gexec
COMMIT;
