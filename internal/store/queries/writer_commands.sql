-- name: WriterCommands :many
-- Readers cannot choose a caller. Only the same task's orchestrator can
-- inspect another writer. Never select environment, stderr or stdout.
SELECT c.id, c.argv, c.state, c.machine, c.source_stamp, c.created, c.launched, c.ended, c.end_state, c.exit
FROM steps AS reader
JOIN steps AS writer ON writer.epic = reader.epic AND writer.task = reader.task
JOIN command_runs AS c ON c.caller = writer.id AND c.action = ''
WHERE reader.id = sqlc.arg(session)
  AND reader.epic <> '' AND reader.task <> '' AND writer.role = 'implementer'
  AND (reader.id = writer.id OR reader.role = 'orchestrator')
ORDER BY c.state = 'ended', c.id DESC
LIMIT sqlc.arg(max_rows)::bigint;

-- name: OpenStepCommands :many
-- The step watch needs only its own command clocks, never argv, output or environment.
SELECT id, producer, state, machine, created, launched FROM command_runs
WHERE caller = $1 AND action = '' AND state <> 'ended' ORDER BY id;
