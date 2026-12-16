-- name: BuildBlocks :many
SELECT b.*, t.state FROM build_blockages b JOIN epic_triggers t
ON t.epic=b.change_id AND t.id=b.episode WHERE b.change_id=? ORDER BY b.task;

-- name: AddBuildBlock :exec
INSERT INTO build_blockages (change_id,task,position,episode,problem,since,observed)
VALUES (?,?,?,?,?,?,?);

-- name: ForgetBuildBlock :exec
DELETE FROM build_blockages WHERE change_id=? AND task=?;

-- name: ObserveBuildBlock :exec
UPDATE build_blockages SET observed=?,problem=? WHERE change_id=? AND task=?;

-- name: EscalateBuildBlock :exec
UPDATE build_blockages SET attention=? WHERE change_id=? AND episode=? AND attention='';

-- name: BuildPlannerUnavailable :exec
UPDATE build_blockages SET attention=sqlc.arg(reason)
WHERE change_id=sqlc.arg(change_id) AND attention='' AND EXISTS (
  SELECT 1 FROM epic_triggers t WHERE t.epic=build_blockages.change_id
  AND t.id=build_blockages.episode AND ((t.state='claimed' AND t.turn=sqlc.arg(turn)) OR (t.state='pending' AND sqlc.arg(turn)=0))
);

-- name: ListBuildAttention :many
SELECT e.phase,a.design,c.contract,c.version,c.revision,b.change_id,b.task,b.episode,b.since,b.problem,b.attention
FROM build_blockages b JOIN delivery_changes c ON c.change_id=b.change_id
JOIN delivery_agreements a ON a.contract=c.contract
JOIN delivery_attention d ON d.contract=c.contract
JOIN epics e ON e.id=b.change_id
JOIN epic_tasks t ON t.epic=b.change_id AND t.seq=b.task
WHERE b.attention<>'' AND d.state='active' AND t.status='open' AND e.paused=0
AND c.revision=(SELECT MAX(p.revision) FROM delivery_plans p WHERE p.contract=c.contract)
ORDER BY b.change_id,b.episode,b.task;

-- name: BuildRecoveryTurn :one
-- Suppress the generic fallback only when the Director receives the entire
-- problem. Mixed turns must still report their unrelated failures.
SELECT CAST(COUNT(*) > 0 AND COUNT(*) = COUNT(b.episode) AS INTEGER)
FROM epic_triggers t
LEFT JOIN build_blockages b ON b.change_id=t.epic AND b.episode=t.id
WHERE t.epic=? AND t.state='claimed' AND t.turn=?
 AND EXISTS (SELECT 1 FROM delivery_changes c JOIN delivery_attention d USING(contract)
  WHERE c.change_id=t.epic AND d.state='active'
  AND c.revision=(SELECT MAX(p.revision) FROM delivery_plans p WHERE p.contract=c.contract));
