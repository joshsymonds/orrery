-- name: LatestShippingInstruction :one
SELECT d.* FROM epic_decisions d
WHERE d.epic = $1 AND d.client_id LIKE 'shipping:%'
ORDER BY d.seq DESC LIMIT 1;
