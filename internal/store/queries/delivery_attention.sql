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

-- name: ListConsumedDeliveryWakes :many
-- The verifying deliveries whose current wake was delivered to session, with
-- the design whose working conversation is their Director. The event id is the
-- one deliveryAttentionEvent gives. Each probe is one caller_events key.
SELECT a.design, d.contract, d.generation, d.snapshot, d.words
FROM delivery_attention d JOIN delivery_agreements a ON a.contract=d.contract
WHERE d.state='verifying' AND d.words<>'' AND EXISTS (
    SELECT 1 FROM caller_events e
    WHERE e.event='delivery:' || d.contract || ':' || d.generation AND e.session=sqlc.arg(session)
);

-- name: ReadyDeliveryAttention :exec
-- Give a verifying delivery the words of a settled collection. The same words
-- again wake no one and keep the progress a re-armed wake was raised for.
INSERT INTO delivery_attention (contract, generation, state, snapshot, words, at)
VALUES (sqlc.arg(contract), 1, 'verifying', '', sqlc.arg(words), sqlc.arg(at))
ON CONFLICT(contract) DO UPDATE SET generation=delivery_attention.generation+1,
    state=excluded.state, snapshot='', words=excluded.words, at=excluded.at
WHERE delivery_attention.state<>excluded.state OR delivery_attention.words<>excluded.words;

-- name: RearmDeliveryAttention :exec
-- Raise a consumed wake again with the same words, recording in snapshot the
-- progress it was raised for. A newer generation, other words or a wake
-- already raised again for the same progress is left as it is.
UPDATE delivery_attention SET generation=generation+1, snapshot=sqlc.arg(snapshot), at=sqlc.arg(at)
WHERE contract=sqlc.arg(contract) AND generation=sqlc.arg(generation) AND state='verifying'
    AND words=sqlc.arg(words) AND snapshot<>sqlc.arg(snapshot);
