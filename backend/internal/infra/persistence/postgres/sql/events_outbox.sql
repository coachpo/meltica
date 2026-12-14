-- name: EnqueueEvents :many
-- An aggregate ID is distinct within a single call, not across calls.
-- Return the key rather than assuming INSERT returns rows in input order.
INSERT INTO events_outbox (
    aggregate_type, aggregate_id, event_type, payload, headers, available_at,
    status, claimed_at
)
SELECT records.kind, records.identifier, records.event_type, records.body::jsonb,
       records.attributes::jsonb, records.available, 'pending', NULL
FROM (
    SELECT unnest(@kinds::text[]) AS kind,
           unnest(@identifiers::text[]) AS identifier,
           unnest(@event_types::text[]) AS event_type,
           unnest(@payloads::text[]) AS body,
           unnest(@headers::text[]) AS attributes,
           unnest(@available::timestamptz[]) AS available
) AS records
RETURNING id, aggregate_id;

-- name: ClaimPendingEvents :many
WITH claimable AS (
    SELECT id
    FROM events_outbox
    WHERE (
        status = 'pending'
        OR (status = 'processing' AND claimed_at < NOW() - sqlc.arg('lease')::interval)
    )
      AND available_at <= NOW()
    ORDER BY available_at ASC
    LIMIT sqlc.arg('limit')::int
    FOR UPDATE SKIP LOCKED
)
UPDATE events_outbox AS outbox
SET
    status = 'processing',
    claimed_at = NOW(),
    attempts = attempts + 1
FROM claimable
WHERE outbox.id = claimable.id
RETURNING outbox.*;

-- name: MarkEventsDelivered :execrows
UPDATE events_outbox
SET
    status = 'delivered',
    delivered = TRUE,
    published_at = NOW(),
    claimed_at = NULL,
    last_error = NULL
WHERE id = ANY(@ids::bigint[]) AND status <> 'quarantined';

-- name: QuarantineEvent :exec
UPDATE events_outbox
SET status = 'quarantined', claimed_at = NULL, last_error = @last_error::text
WHERE id = @id::bigint AND status IN ('pending', 'processing');

-- name: ResetEventForRetry :one
UPDATE events_outbox
SET
    status = 'pending',
    delivered = FALSE,
    claimed_at = NULL,
    last_error = @last_error::text,
    available_at = NOW() + INTERVAL '30 seconds'
WHERE id = @id::bigint
  AND status IN ('pending', 'processing')
RETURNING *;

-- name: DeleteEvent :exec
DELETE FROM events_outbox
WHERE id = @id::bigint;
