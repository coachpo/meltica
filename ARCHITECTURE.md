# Meltica architecture

## Ownership

- The [gateway](backend/README.md) connects to exchanges, applies risk limits, runs strategies and persists order history in PostgreSQL.
- The [operator UI](frontend/README.md) calls the gateway. It neither reads bundles from disk nor connects to exchanges directly.
- The [strategy registry](strategy/README.md) is a deployable set of source revisions and aliases. The gateway loads a configured copy; a repository edit does not by itself change a running instance.

## Data flow

Adapters deliver normalized events to subscribed instances. Order requests pass through the gateway’s risk checks and the selected provider. Execution reports feed the runtime and persisted history; the browser reads those records, not an exchange account. [Provider balances](backend/internal/infra/server/http/provider_handlers.go) are stored snapshots, so an empty result does not establish a zero exchange balance.

Use the [OpenAPI document](frontend/frontend-api.yaml) for wire types and the [control-plane contract](docs/control-plane.md) for lifecycle and error semantics. [Terminology](docs/glossary.md) distinguishes revisions, aliases and instances. The [upload decision](docs/adr/0001-source-owned-metadata.md) explains why identity comes from source.

See [operations](docs/operations.md) for activation order, trust boundaries, recovery and release checks.
