-- name: TryRestoreBarrier :one
-- Shared by context replacement and startup. Not the order-writer
-- session lock: a restore may finish on a different pool connection.
SELECT pg_try_advisory_xact_lock(308777629537::bigint)::boolean AS acquired;

-- name: BeginContextWrite :one
-- Multiple control writes may coexist while startup must observe none.
SELECT pg_try_advisory_xact_lock_shared(308777629537::bigint)::boolean AS acquired,
       pg_current_xact_id()::text AS tx_id;

-- name: RestoreTransactionStatus :one
SELECT CASE WHEN pg_is_in_recovery() THEN 'unknown'
            ELSE COALESCE(pg_xact_status(CAST(sqlc.arg(tx_id)::text AS xid8)), 'unknown')
       END::text AS status;
