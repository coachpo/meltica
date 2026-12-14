-- name: InsertOrder :one
INSERT INTO orders (
    id,
    provider_id,
    strategy_instance_id,
    client_order_id,
    owner_key,
    instrument,
    side,
    order_type,
    quantity,
    price,
    state,
    external_order_ref,
    placed_at,
    acknowledged_at,
    completed_at,
    metadata
)
VALUES (
    COALESCE(@id::uuid, gen_random_uuid()),
    @provider_id::bigint,
    sqlc.narg('strategy_instance_id')::uuid,
    @client_order_id::text,
    @owner_key::text,
    @instrument::text,
    @side::text,
    @order_type::text,
    @quantity::numeric,
    sqlc.narg('price')::numeric,
    @state::text,
    sqlc.narg('external_order_ref')::text,
    COALESCE(sqlc.narg('placed_at')::timestamptz, NOW()),
    sqlc.narg('acknowledged_at')::timestamptz,
    sqlc.narg('completed_at')::timestamptz,
    COALESCE(sqlc.narg('metadata')::jsonb, '{}'::jsonb)
)
ON CONFLICT (id) DO NOTHING
RETURNING *;

-- name: UpdateOrderState :one
UPDATE orders
SET
    state = @state::text,
    external_order_ref = COALESCE(sqlc.narg('external_order_ref')::text, external_order_ref),
    acknowledged_at = COALESCE(acknowledged_at, sqlc.narg('acknowledged_at')::timestamptz),
    completed_at = COALESCE(sqlc.narg('completed_at')::timestamptz, completed_at),
    metadata = (metadata - 'awaitingDispatch') || COALESCE(sqlc.narg('metadata')::jsonb, '{}'::jsonb),
    updated_at = NOW()
WHERE id = @id::uuid
  AND (NOT @only_pending::boolean OR state = 'PENDING')
RETURNING *;

-- name: LockOrder :one
SELECT o.id::text AS order_id, o.state, o.side, o.order_type,
       COALESCE(si.id::text, '')::text AS origin_id, si.retired_at,
       COALESCE(o.price::text, '')::text AS limit_price,
       COALESCE(o.external_order_ref, '')::text AS external_ref,
       o.quantity::text AS quantity, o.metadata, COALESCE(si.instance_id, '')::text AS instance_id
FROM orders o
JOIN providers p ON p.id = o.provider_id
LEFT JOIN strategy_instances si ON si.id = o.strategy_instance_id
WHERE p.alias = @provider_alias::text
  AND o.instrument = @instrument::text
  AND o.client_order_id = @client_order_id::text
FOR UPDATE OF o;

-- name: ListOpenOrders :many
SELECT p.alias, COALESCE(si.instance_id, '')::text AS instance_id,
       COALESCE(si.id::text, '')::text AS origin_id,
       o.client_order_id, o.owner_key, o.state, o.order_type,
       (o.metadata ? 'localRejection')::boolean AS local_rejection,
       (o.metadata ? 'awaitingDispatch')::boolean AS awaiting_dispatch,
       COALESCE(o.external_order_ref, '')::text AS external_ref,
       o.instrument, o.side, o.quantity::text AS quantity,
       COALESCE(o.price::text, o.metadata->>'reservationPrice', '')::text AS price,
       COALESCE(o.metadata->>'filledQuantity', '0')::text AS filled,
       COALESCE(o.metadata->>'avgFillPrice', '')::text AS average,
       COALESCE(o.metadata->'fillBoundaries', '{}'::jsonb)::jsonb AS boundaries
FROM orders o
JOIN providers p ON p.id = o.provider_id
LEFT JOIN strategy_instances si ON si.id = o.strategy_instance_id
WHERE o.state IN ('PENDING','ACK','PARTIAL') OR o.client_order_id = ANY(@pending::text[])
ORDER BY o.placed_at, o.client_order_id;

-- name: ListExecutedPositions :many
SELECT o.instrument,
       SUM(CASE WHEN upper(o.side) = 'SELL' THEN -e.fill_quantity ELSE e.fill_quantity END)::text AS quantity
FROM executions e JOIN orders o ON o.id = e.order_id
GROUP BY o.instrument;

-- name: ListOrders :many
SELECT
    o.id::text AS order_id,
    COALESCE(si.id::text, '')::text AS origin_id, si.retired_at,
    COALESCE(si.strategy_identifier, '')::text AS strategy,
    COALESCE(si.metadata->'strategy'->>'Hash', '')::text AS strategy_hash,
    p.alias AS provider_alias,
    COALESCE(si.instance_id, '') AS strategy_instance_id,
    o.client_order_id,
    o.instrument,
    o.side,
    o.order_type,
    o.quantity::text AS quantity_text,
    CASE
        WHEN o.price IS NULL THEN ''::text
        ELSE o.price::text
    END AS price_text,
    o.state,
    o.external_order_ref,
    o.placed_at,
    o.acknowledged_at,
    o.completed_at,
    o.metadata AS metadata_json,
    o.created_at,
    o.updated_at
FROM orders o
JOIN providers p ON p.id = o.provider_id
LEFT JOIN strategy_instances si ON si.id = o.strategy_instance_id
WHERE (
    sqlc.narg('strategy_instance')::text IS NULL
    OR (si.instance_id = sqlc.narg('strategy_instance')::text AND si.retired_at IS NULL)
) AND (
    sqlc.narg('provider_alias')::text IS NULL
    OR p.alias = sqlc.narg('provider_alias')::text
) AND (
    sqlc.narg('states')::text[] IS NULL
    OR o.state = ANY(sqlc.narg('states')::text[])
)
AND (sqlc.narg('origin_id')::uuid IS NULL OR si.id = sqlc.narg('origin_id')::uuid)
AND (sqlc.narg('order_id')::uuid IS NULL OR o.id = sqlc.narg('order_id')::uuid)
AND (NOT @archived_only::boolean OR si.retired_at IS NOT NULL)
AND (@search::text = '' OR strpos(lower(concat_ws(' ', si.instance_id, si.strategy_identifier, o.instrument, p.alias, o.id, o.external_order_ref, o.client_order_id)), lower(@search::text)) > 0)
ORDER BY o.placed_at DESC, o.id DESC
LIMIT sqlc.arg('limit')::int OFFSET @skip_rows::int;

-- name: RaiseReservation :execrows
UPDATE orders
SET metadata = jsonb_set(metadata, '{reservationPrice}', to_jsonb(@valuation::text)),
    updated_at = NOW()
WHERE id = CAST(@id::text AS uuid) AND state = 'PENDING'
  AND owner_key = @owner_key::text AND order_type = 'Market'
  AND (metadata->>'reservationPrice')::numeric < CAST(@valuation::text AS numeric);

-- name: ArmOrder :execrows
UPDATE orders
SET metadata = metadata - 'awaitingDispatch', updated_at = NOW()
WHERE id = CAST(@id::text AS uuid) AND owner_key = @owner_key::text
    AND state = 'PENDING' AND metadata ? 'awaitingDispatch';

-- name: BindOrderReceipt :execrows
UPDATE orders AS o
SET external_order_ref = @external_ref::text, updated_at = NOW()
FROM providers p
WHERE o.provider_id = p.id AND p.alias = @provider_alias::text
    AND o.instrument = @instrument::text AND o.client_order_id = @client_id::text
    AND o.owner_key = @owner_key::text AND o.state = 'PENDING'
    AND NOT (o.metadata ? 'awaitingDispatch')
    AND (o.external_order_ref IS NULL OR o.external_order_ref = @external_ref::text);

-- name: VenueIDAlreadyBound :one
SELECT EXISTS (
    SELECT 1
    FROM orders current_order
    JOIN orders other ON current_order.owner_key = other.owner_key
        AND current_order.instrument = other.instrument AND current_order.id <> other.id
    WHERE current_order.id = @order_id::uuid
      AND other.owner_key <> '' AND other.external_order_ref <> ''
      AND other.external_order_ref = @external_ref::text
) AS claimed;
