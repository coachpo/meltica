# Meltica Gateway

The gateway ingests market data, runs JavaScript strategies and exposes a control API. It needs PostgreSQL even when no providers are configured.

## Local start

Use the Go toolchain declared in [go.mod](go.mod). Set `MELTICA_CONFIG_PATH` to a private, untracked copy of the [example](config/app.example.yaml). Check the database target and automatic migration setting before starting. Use an isolated, writable registry directory; paths are relative to the gateway’s working directory.

```bash
cd backend
make run CONFIG_FILE="$MELTICA_CONFIG_PATH"
```

Confirm the control API is listening at the configured address. A registry can be empty: if the file is required, a missing manifest stops startup; otherwise a missing manifest can be initialized as an empty registry. A missing script referenced by a manifest is an error. When running from `backend/`, the [example](config/app.example.yaml) looks in `backend/strategies/`. For a populated registry, copy the [registry manifest and corresponding script directories](../strategy/README.md) together. See [operations](docs/operations.md) for recovery.

## Scope and gaps

Execution fees and risk positions do not provide portfolio accounting, live P&L, tick history or a market replay simulator. Order amendment, bulk execution, advanced order types and cross-venue order splitting remain outside the available controls.

Scale-out with external brokers, centralized log collection, deployment automation and venue integration, fault injection and latency regression coverage remain open. CPU pinning, NUMA tuning, lock-free data structures and model optimization are deferred. See the [production gates](../docs/operations.md#production-gates).

[Architecture and contracts](ARCHITECTURE.md) · [Contributing](CONTRIBUTING.md)
