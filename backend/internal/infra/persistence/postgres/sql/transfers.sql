-- A claim can still be committing when its caller loses the response.
-- Keep it visible to the barrier even before a SELECT can see its row.
-- name: TryTransferClaim :one
SELECT pg_try_advisory_xact_lock(hashtextextended('meltica:transfer:' || @provider::text, 0))::boolean AS acquired;

-- name: TryTransferReview :one
SELECT COALESCE(bool_and(pg_try_advisory_xact_lock_shared(
    hashtextextended('meltica:transfer:' || alias, 0)
)), true)::boolean AS acquired
FROM unnest(@providers::text[]) AS names(alias);

-- name: UnresolvedTransfers :many
SELECT * FROM internal_transfers
WHERE state IN ('pending', 'unknown')
  AND terms->>'provider' = ANY(@providers::text[])
ORDER BY request_id;

-- name: ClaimTransfer :execrows
INSERT INTO internal_transfers (
    request_id, terms, owner_key, claim_hash, requested_ms, updated_ms, state, code
) VALUES (
    CAST(sqlc.arg(id)::text AS uuid), @terms::jsonb, @owner_key::text, @claim_hash::text,
    @requested_ms::bigint, @requested_ms::bigint, 'unknown', 'awaiting_dispatch'
)
ON CONFLICT(request_id) DO NOTHING;

-- name: TransferByID :one
SELECT * FROM internal_transfers WHERE request_id = CAST(sqlc.arg(id)::text AS uuid);

-- name: Transfers :many
SELECT * FROM internal_transfers
WHERE (@provider::text='' OR terms->>'provider' = @provider::text)
  AND (@status::text='' OR state = @status::text
    OR (@status::text='unresolved' AND state IN ('pending','unknown')))
  AND (@query_text::text='' OR strpos(lower(concat_ws(' ',terms->>'provider',
    terms->>'account',terms->>'asset',request_id::text,venue_id)),lower(@query_text::text)) > 0)
ORDER BY requested_ms DESC, request_id
LIMIT sqlc.arg(page_size)::int OFFSET sqlc.arg(page_offset)::int;

-- name: UpdateTransfer :execrows
UPDATE internal_transfers
SET state = @state::text, code = @code::text, venue_id = @venue_id::text,
    updated_ms = @updated_ms::bigint, version = version + 1
WHERE request_id = CAST(sqlc.arg(id)::text AS uuid) AND version = @version::bigint
    AND state IN ('pending', 'unknown')
    AND (venue_id = '' OR venue_id = @venue_id::text);

-- name: UnsettledDebit :one
SELECT EXISTS (
    SELECT 1 FROM internal_transfers
    WHERE owner_key = @owner_key::text AND terms->>'asset' = @asset::text
      AND terms->>'from' = @wallet::text AND state IN ('pending', 'unknown')
      AND request_id::text <> @except_id::text
    UNION ALL
    SELECT 1 FROM orders
    WHERE owner_key = @owner_key::text AND (state = 'PENDING' OR client_order_id = ANY(@pending::text[]))
      AND metadata->>'debitWallet' = @wallet::text AND metadata->>'debitAsset' = @asset::text
);
