# Operating Meltica

## Local stack

Use a separate database and a writable copy of the [strategy registry](../strategy/README.md) for experiments. The gateway may migrate its database on startup and its module API can change files under the configured registry. A context restore can also remove runtime resources.

Start the [gateway](../backend/README.md), verify the catalog and provider state, then start the [operator UI](../frontend/README.md) against that gateway. The browser, not just the UI host, needs access. Grafana in the [telemetry stack](../backend/docs/operations.md#telemetry) and the UI both default to host port 3000; choose different ports when running both.

## Strategy activation and retirement

1. Follow the [control-plane contract](control-plane.md#revision-management) for uploads, or publish a complete [registry revision](../strategy/CONTRIBUTING.md). Check the configured directory, file digest and manifest together when a module is missing.
2. Export the registry and compare tag targets before promotion. Inspect usage, including stopped pins. When rolling a specific selector, target it explicitly and verify the resulting hash, instance state and active count. For a rollback, move the alias back to a retained revision and recheck the same evidence; a hash-pinned instance does not follow a moved alias. A saved selector can use the resolved revision’s own tag rather than the alias you supplied.
3. Before retirement, save the usage export for audit. Stop and detach consumers, including dormant references, and move aliases off the revision. Delete by exact revision only after all references are gone: a bare name targets the entire strategy. Deletion can remove source files. Keep the revision needed for rollback.

## Context recovery

The context export covers runtime providers and instances plus risk configuration. It excludes baseline resources, strips recognized provider secrets and does not back up source files or transaction history. Treat the export as sensitive: redaction is not proof that arbitrary configuration contains no secrets.

Check registered strategies, provider references, scope and risk limits before restoring. Restore reconciles runtime resources to the payload, not an additive import. If application fails after preflight, inspect the resulting state before retrying. Confirm the configuration and required credentials, start providers, then start instances. [Snapshot recovery](../backend/internal/app/lambda/runtime/strategy_persistence.go) resolves the saved identifier again. Compare the effective hash with the intended revision and verify risk limits before resuming activity.

## Production gates

- Protect the control plane with TLS and access control. The gateway’s bearer check covers writes when configured, not reads. Verify a missing or invalid token is rejected on writes and verify the intended read boundary separately. The [route tests](../backend/internal/infra/server/http/server_test.go) distinguish those cases.
- Resolve credential storage and rotation before using real accounts. Browser public variables are visible to clients, and [provider snapshots](../backend/internal/app/provider/manager.go) can persist raw configuration in PostgreSQL. Verify the served client, backups, logs and database access boundaries separately; inspect redaction with test values only.
- Apply the [gateway migration, failover and telemetry checks](../backend/docs/operations.md) for the target. An image build is not evidence that these checks ran or a deployment exists.
