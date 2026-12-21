-- Fixed historical sample for model-returns.md. Aggregate output only.
-- Use a PostgreSQL reader with psql -X -v ON_ERROR_STOP=1 -f model-returns.sql.
BEGIN READ ONLY;
SET LOCAL statement_timeout = '3500ms';
SET LOCAL lock_timeout = '300ms';
WITH sample AS MATERIALIZED (
    SELECT role, agent, task, started, ended, status, end_value,
           result::jsonb AS j, octet_length(result) AS bytes,
           CASE WHEN role IN ('implementer','orchestrator') THEN prompt END AS brief
    FROM steps
    WHERE epic = 'orrery-0668c87/provider-setup-v2'
      AND ended BETWEEN 1 AND 1797874806
      AND result LIKE '{%'
), writers AS (
    SELECT s.status, s.j, s.bytes, later.writer, later.orchestrator
    FROM sample s
    CROSS JOIN LATERAL (
        SELECT bool_or(y.role = 'implementer') AS writer, bool_or(y.role = 'orchestrator') AS orchestrator
        FROM sample y
        WHERE y.task = s.task AND y.started >= s.ended
          AND y.role IN ('implementer','orchestrator')
          AND strpos(y.brief, nullif(s.j->>'summary','')) > 0
    ) later
    WHERE s.role = 'implementer' AND s.status IN ('done','blocked','needs_context')
      AND s.end_value IN ('done','returned')
), verifiers AS (
    SELECT *, CASE
        WHEN j ? 'claims' THEN 'claims'
        WHEN j ? 'choices' THEN 'choices'
        WHEN j ? 'tests' THEN 'identification'
        WHEN j ? 'observed' THEN 'witness'
        WHEN j ? 'reviewUncertainties' THEN 'joint'
        WHEN j ? 'separateSample' THEN 'selection'
        ELSE 'other' END AS shape
    FROM sample WHERE agent = 'verifier' AND role = 'evidence-judge'
), measures AS (
    SELECT '1 stored' AS scope, role || '/' || agent AS group_name, count(*) AS n,
        jsonb_build_object('bytes', sum(bytes)) AS details
    FROM sample GROUP BY role, agent
    UNION ALL
    SELECT '2 writer', status, count(*), jsonb_build_object(
        'bytes', sum(bytes), 'summary_bytes',sum(octet_length(j->>'summary')),
        'in_writer',count(*) FILTER (WHERE writer),
        'in_orchestrator',count(*) FILTER (WHERE orchestrator),
        'in_either',count(*) FILTER (WHERE writer OR orchestrator),
        'questions',count(*) FILTER (WHERE btrim(j->>'question') <> ''),
        'commits',count(*) FILTER (WHERE j->>'commit' <> ''),
        'file_declarations',count(*) FILTER (WHERE jsonb_array_length(j->'declared_files') > 0),
        'gate_declarations',count(*) FILTER (WHERE jsonb_array_length(j->'gate_changes') > 0))
    FROM writers GROUP BY status
    UNION ALL
    SELECT '2 writer brief', 'instructions', count(*), jsonb_build_object(
        'doubt', count(*) FILTER (WHERE strpos(brief,'names anything you doubt') > 0),
        'any_status', count(*) FILTER (WHERE strpos(brief,'whatever your status') > 0),
        'summary', count(*) FILTER (WHERE strpos(brief,'named in summary') > 0),
        'commit', count(*) FILTER (WHERE strpos(brief,'commit set to the full id') > 0),
        'finding', count(*) FILTER (WHERE strpos(brief,'Finding.Observed') > 0))
    FROM sample WHERE role = 'implementer' AND status IN ('done','blocked','needs_context')
      AND end_value IN ('done','returned')
    UNION ALL
    SELECT '3 verifier', shape, count(*), jsonb_build_object(
        'bytes',sum(bytes), 'reason_bytes',sum(octet_length(j->>'reason')),
        'rows',sum(jsonb_array_length(coalesce(j->'claims',j->'choices'))),
        'doubts',count(*) FILTER (WHERE jsonb_array_length(coalesce(j->'reviewUncertainties',j->'uncertainties')) > 0))
    FROM verifiers GROUP BY shape
    UNION ALL
    SELECT '4 verifier rows', row_item->>'action', count(*), jsonb_build_object(
        'doubts',count(*) FILTER (WHERE jsonb_array_length(coalesce(row_item->'reviewUncertainties',row_item->'uncertainties')) > 0))
    FROM verifiers CROSS JOIN LATERAL jsonb_array_elements(coalesce(j->'claims',j->'choices')) row_item
    GROUP BY row_item->>'action'
    UNION ALL
    SELECT '5 orchestrator', status || '/' || (j->>'decision'), count(*), jsonb_build_object(
        'evidence_bytes',sum(octet_length(j->>'evidence')),
        'empty_version_changes',count(*) FILTER (WHERE j#>>'{version,changed}' = '[]'),
        'empty_question_text',count(*) FILTER (WHERE j#>>'{question,text}' = ''))
    FROM sample WHERE role = 'orchestrator' GROUP BY status, j->>'decision'
    UNION ALL
    SELECT '6 planner', key, count(*), jsonb_build_object(
        'empty',count(*) FILTER (WHERE value::text IN ('""','[]','{}','null')),
        'jsonb_bytes',sum(octet_length(value::text)))
    FROM sample CROSS JOIN LATERAL jsonb_each(j) WHERE role = 'planner' GROUP BY key
)
SELECT * FROM measures ORDER BY scope, group_name;
ROLLBACK;
