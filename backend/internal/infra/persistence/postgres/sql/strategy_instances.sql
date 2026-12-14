-- name: UpsertStrategyInstance :one
WITH previous AS (
    UPDATE strategy_instances
    SET retired_at = now(), updated_at = now(), status = 'stopped'
    WHERE instance_id = @instance_id::text AND retired_at IS NULL AND id <> @origin_id::uuid
    RETURNING id
)
INSERT INTO strategy_instances (
    id, instance_id, strategy_identifier, tag, status, config_hash, description, metadata, updated_at
)
SELECT @origin_id::uuid, @instance_id::text, @strategy_identifier::text, @tag::text,
    @status::text, @config_hash::text, @description::text, @metadata::jsonb, now()
FROM (SELECT count(*) FROM previous) AS prior
ON CONFLICT (id) DO UPDATE SET
    tag = EXCLUDED.tag,
    status = EXCLUDED.status,
    config_hash = EXCLUDED.config_hash,
    description = EXCLUDED.description,
    metadata = EXCLUDED.metadata,
    retired_at = NULL,
    updated_at = now()
WHERE strategy_instances.instance_id = EXCLUDED.instance_id
  AND strategy_instances.strategy_identifier = EXCLUDED.strategy_identifier
  AND strategy_instances.metadata->'strategy'->>'Hash' IS NOT DISTINCT FROM EXCLUDED.metadata->'strategy'->>'Hash'
  -- Pins persisted before multiple script APIs were introduced used API 1.
  AND coalesce(strategy_instances.metadata->'strategy'->>'Contract','1') = coalesce(EXCLUDED.metadata->'strategy'->>'Contract','1')
  AND strategy_instances.metadata->'providerSymbols' IS NOT DISTINCT FROM EXCLUDED.metadata->'providerSymbols'
RETURNING *;

-- name: GetStrategyInternalID :one
SELECT id FROM strategy_instances WHERE instance_id = @instance_id::text AND retired_at IS NULL;

-- name: RetireStrategyInstance :exec
UPDATE strategy_instances SET retired_at = now(), updated_at = now(), status = 'stopped'
WHERE instance_id = @instance_id::text AND retired_at IS NULL;

-- name: ListStrategyInstances :many
SELECT * FROM strategy_instances WHERE retired_at IS NULL ORDER BY instance_id;
