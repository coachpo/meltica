-- name: ListStrategySources :many
SELECT * FROM strategy_sources ORDER BY display_name, repository_url, git_ref, source_id;

-- name: StrategySource :one
SELECT * FROM strategy_sources WHERE source_id = CAST(@id::text AS uuid);

-- name: HoldStrategySource :one
-- Lock the parent first. Sync cannot change the manifest or bytes while
-- registration is publishing a revision from this source.
SELECT * FROM strategy_sources WHERE source_id = CAST(@id::text AS uuid) FOR SHARE;

-- name: AddStrategySource :exec
INSERT INTO strategy_sources(source_id, repository_url, requested_ref, git_ref)
VALUES (CAST(@id::text AS uuid), @repository_url, @git_ref, @git_ref);

-- name: RemoveStrategySource :execrows
DELETE FROM strategy_sources WHERE source_id = CAST(@id::text AS uuid)
    AND sync_revision = @previous::bigint;

-- name: FailStrategySync :execrows
UPDATE strategy_sources
SET sync_revision = sync_revision + 1, sync_error = @sync_error
WHERE source_id = CAST(@id::text AS uuid) AND sync_revision = @previous::bigint;

-- name: SaveStrategySync :execrows
UPDATE strategy_sources
SET sync_revision = sync_revision + 1, sync_error = '', display_name = @display_name,
    git_ref = @git_ref, commit_id = @commit_id, synced_ms = @synced_ms
WHERE source_id = CAST(@id::text AS uuid) AND sync_revision = @previous::bigint;

-- name: ClearSourceRevisions :exec
DELETE FROM strategy_source_revisions WHERE source_id = CAST(@id::text AS uuid);

-- name: AddSourceRevision :exec
INSERT INTO strategy_source_revisions(source_id, name, hash, tag, contract, aliases, script)
VALUES (CAST(@id::text AS uuid), @name, @hash, @tag, @contract, @aliases, @script);

-- name: SourceRevisions :many
SELECT * FROM strategy_source_revisions WHERE source_id = CAST(@id::text AS uuid)
ORDER BY name COLLATE "C", hash;
