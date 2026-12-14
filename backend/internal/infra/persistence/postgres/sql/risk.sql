-- name: LockOrderGate :one
SELECT pg_try_advisory_lock(308777629536::bigint)::boolean AS acquired;

-- name: UnlockOrderGate :one
SELECT pg_advisory_unlock(308777629536::bigint)::boolean AS released;

-- name: OrderGateUnclean :one
SELECT dirty FROM order_gate WHERE singleton;

-- name: OpenOrderGate :one
UPDATE order_gate
SET latch = CASE WHEN dirty AND latch = '' THEN 'interrupted' ELSE latch END,
    dirty = true, revision = gen_random_uuid()::text
WHERE singleton
RETURNING *;

-- name: CheckpointOrderGate :execrows
UPDATE order_gate
SET latch = @latch::text, breaches = @breaches::bigint, pending = @pending::jsonb,
    cooldown_until = @cooldown_until::text, revision = @revision::text
WHERE singleton AND dirty AND revision = @expected::text;

-- name: VerifyOrderGate :one
SELECT EXISTS(SELECT 1 FROM order_gate WHERE singleton AND dirty AND revision = @revision::text)::boolean AS current_gate;

-- name: CloseOrderGate :execrows
UPDATE order_gate SET dirty = false WHERE singleton AND dirty AND revision = @revision::text;
