# Gateway operations

## Startup and recovery

Use a configuration derived from the [example](../config/app.example.yaml). The binary prefers `-config` over `MELTICA_CONFIG_PATH`; `make run` supplies the flag itself. Gateway database access and startup migrations use the selected configuration, not the migration runner’s environment. Check the target before enabling automatic migration.

At [startup](../cmd/gateway/main.go), providers restored only from snapshots do not start automatically. A configured provider replaces a snapshot of the same name and starts. Check the log for restore errors even if the API is listening. Previously running strategy snapshots can attempt to start again. [Runtime limit updates](../internal/app/lambda/runtime/risk_config.go) do not rewrite the [startup configuration](../internal/app/lambda/runtime/manager.go). After a restart, check startup failures, running providers, instance pins and effective risk limits. A [context restore](../../docs/operations.md#context-recovery) has different restart semantics.

## PostgreSQL

Run migration commands in `backend/`. Set `DATABASE_URL` explicitly for the target. For a database that must be retained, take a snapshot or point-in-time backup before applying changes. Check standbys and confirm streaming WAL apply lag is under one second. Confirm alert coverage for pool pressure and migration outcomes. These inherited checks are not performed by the runner; external alert provisioning is unverified.

1. `make migrate` applies pending changes. Check the exit status and the runner’s `database migrations applied successfully` or `database migrations up-to-date` message. Verify application connectivity on the target; a disposable contract database cannot certify it.
2. For an authorized one-step rollback, `make migrate-down` rolls back one version. Do not repeat it blindly. If a partial migration changed data, recover from backup; after correcting the failure, reapply and verify.
3. During failover, verify the promoted primary’s schema, apply pending migrations there if needed, switch the application DSN and check connectivity and [pool gauges](../internal/infra/persistence/postgres/pool_metrics.go).

For large table rewrites, schedule `VACUUM (ANALYZE)` off peak and check dead tuples and index bloat against the target’s operational thresholds. Site-specific thresholds are unverified.

## Telemetry

For the development stack, inspect the [Compose service definitions](../deployments/telemetry/docker-compose.yml), [collector pipeline](../deployments/telemetry/otel-collector-config.yaml) and [Prometheus scrape target](../deployments/telemetry/prometheus.yml) together. The gateway sends OTLP/HTTP to the receiver; Prometheus pulls the exporter. Exposing a host port is not a health check.

In Grafana, import the [dashboard JSON files](dashboards) and select the provisioned [Prometheus data source](../deployments/telemetry/grafana-datasources.yml). The [example configuration](../config/app.example.yaml) disables metrics, and `OTEL_ENABLED=false` disables telemetry altogether. When a panel is empty, check both switches, inspect an emitted series at the collector, verify the scrape target is up, then compare the panel query and label filters with that series. Gateway initialization alone does not prove delivery.

The [exporter](../internal/infra/telemetry/telemetry.go) strips the endpoint scheme. Changing `http://` to `https://` alone leaves an insecure transport insecure. Before production use, disable `otlpInsecure`, enable TLS at both ends of OTLP and verify the gateway rejects untrusted certificates. Restrict network access, authenticate Prometheus access and use mutual TLS for the collector–Prometheus link. Verify that a scrape without the client certificate fails and an authorized scrape succeeds. The development stack is not evidence these gates have passed.

## Event gaps

- For `borrow canonical event failed`, check pool exhaustion and that [event ownership](event-lifecycle.md) is released on every exit path.
- For a surge in duplicate drops, compare upstream replay with event ID generation. For delivery errors, check subscriber buffer pressure and whether consumers drain their channels.
