-- name: DeliveryCollects :one
-- A delivery collects fulfillment proof when any of its Changes is pinned to
-- proof stages. PendingFulfillments lists exactly these deliveries.
SELECT CAST((EXISTS (
    SELECT 1 FROM delivery_changes d JOIN proof_pins p ON p.change_id=d.change_id
    WHERE d.contract=sqlc.arg(contract) AND (convert_from(p.pin_json,'UTF8')::json #>> '{stages}') IS NOT NULL
))::integer AS BIGINT);

-- name: EnterDeliveryAttention :exec
-- Enter a state once. A repeat of the current state keeps its words and
-- generation, so a refresh never replaces a wake already given.
INSERT INTO delivery_attention (contract, generation, state, snapshot, words, at)
VALUES ($1, 1, $2, '', $3, $4)
ON CONFLICT(contract) DO UPDATE SET generation=delivery_attention.generation+1,
    state=excluded.state, snapshot='', words=excluded.words, at=excluded.at
WHERE delivery_attention.state<>excluded.state;
