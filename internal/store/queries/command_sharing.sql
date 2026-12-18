-- name: LiveCommandProducer :one
SELECT id FROM command_runs
WHERE action = $1 AND action <> '' AND state <> 'ended' AND fenced = 0;

-- name: BindCommandAction :exec
UPDATE command_runs SET action = $1 WHERE id = $2;

-- name: SubscribeCommand :exec
UPDATE command_runs AS subscriber SET producer = producer_row.id,
  state = producer_row.state, machine = producer_row.machine, grant_id = producer_row.grant_id,
  holder = producer_row.holder, launched = producer_row.launched, source_stamp = producer_row.source_stamp
FROM command_runs AS producer_row
WHERE producer_row.id = sqlc.narg(physical) AND subscriber.id = sqlc.arg(id);

-- name: EndCommandSubscribers :many
UPDATE command_runs SET state = 'ended', end_state = sqlc.arg(end_state), exit = sqlc.arg(exit),
    reason = sqlc.arg(reason), ended = sqlc.arg(ended)
WHERE producer = sqlc.arg(physical) AND state <> 'ended'
RETURNING id;

-- name: StopCommandSubscriber :execrows
UPDATE command_runs SET state = 'ended', end_state = 'stopped', fenced = 1, exit = -1, reason = $1, ended = $2
WHERE id = $3 AND producer IS NOT NULL AND state <> 'ended';

-- name: FenceIdleCommand :execrows
UPDATE command_runs SET fenced = 1
WHERE command_runs.id = sqlc.arg(id) AND state = 'queued' AND admitted = 0 AND fenced = 0 AND action <> ''
AND NOT EXISTS (SELECT 1 FROM command_runs AS c WHERE c.producer = sqlc.arg(id) AND c.state <> 'ended');

-- name: FenceCommand :exec
UPDATE command_runs SET fenced = 1 WHERE id = $1 AND action <> '' AND state <> 'ended';

-- name: AdmitCommand :execrows
UPDATE command_runs SET admitted = 1 WHERE id = $1 AND action <> '' AND fenced = 0 AND state <> 'ended';

-- name: CommandDemand :one
SELECT COUNT(*) OVER () AS subscribers, created
FROM command_runs WHERE producer = $1 AND state <> 'ended'
ORDER BY created NULLS FIRST LIMIT 1;

-- name: CommandDemands :many
SELECT DISTINCT ON (producer) producer, COUNT(*) OVER (PARTITION BY producer) AS subscribers, created
FROM command_runs
WHERE producer = ANY(sqlc.arg(producers)::bigint[]) AND state <> 'ended'
ORDER BY producer, created NULLS FIRST;
