-- name: LiveCommandProducer :one
SELECT id FROM command_runs
WHERE action = ? AND action <> '' AND state <> 'ended' AND fenced = 0;

-- name: BindCommandAction :exec
UPDATE command_runs SET action = ? WHERE id = ?;

-- name: SubscribeCommand :exec
-- Positional reuse because sqlc does not rewrite macros inside tuple assignments.
UPDATE command_runs SET producer = sqlc.arg(physical),
    (state, machine, grant_id, holder, launched, source_stamp) =
    (SELECT state, machine, grant_id, holder, launched, source_stamp FROM command_runs WHERE id = ?1)
WHERE id = sqlc.arg(id);

-- name: EndCommandSubscribers :many
UPDATE command_runs SET state = 'ended', end_state = sqlc.arg(end_state), exit = sqlc.arg(exit),
    reason = sqlc.arg(reason), ended = sqlc.arg(ended)
WHERE producer = sqlc.arg(physical) AND state <> 'ended'
RETURNING id;

-- name: StopCommandSubscriber :execrows
UPDATE command_runs SET state = 'ended', end_state = 'stopped', fenced = 1, exit = -1, reason = ?, ended = ?
WHERE id = ? AND producer IS NOT NULL AND state <> 'ended';

-- name: FenceIdleCommand :execrows
UPDATE command_runs SET fenced = 1
WHERE command_runs.id = sqlc.arg(id) AND state = 'queued' AND admitted = 0 AND fenced = 0 AND action <> ''
AND NOT EXISTS (SELECT 1 FROM command_runs AS c WHERE c.producer = sqlc.arg(id) AND c.state <> 'ended');

-- name: FenceCommand :exec
UPDATE command_runs SET fenced = 1 WHERE id = ? AND action <> '' AND state <> 'ended';

-- name: AdmitCommand :execrows
UPDATE command_runs SET admitted = 1 WHERE id = ? AND action <> '' AND fenced = 0 AND state <> 'ended';

-- name: CommandDemand :one
SELECT COUNT(*) OVER () AS subscribers, created
FROM command_runs WHERE producer = ? AND state <> 'ended'
ORDER BY created LIMIT 1;
