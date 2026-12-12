# Gateway architecture

## Boundaries

The [gateway](cmd/gateway/main.go) owns startup and shutdown. [Application services](internal/app) orchestrate provider lifecycles, subscriptions and strategy instances. [Domain contracts](internal/domain) own canonical payloads, store interfaces and errors without I/O. [Infrastructure](internal/infra) owns exchange connections, HTTP, storage and telemetry.

The [dispatcher](internal/app/dispatcher) reconciles subscription changes and deduplicates incoming events. [Adapters](docs/exchange-onboarding.md) normalize venue messages; the [delivery contract](docs/event-lifecycle.md) governs fan-out, replay and ownership. [Adapter acceptance](docs/adapter-e2e.md) distinguishes local fixtures from trading readiness.

The [strategy runtime](internal/app/lambda/runtime) owns instance lifecycles and revision pins. [Core](internal/app/lambda/core) applies risk checks around order submission and consumes execution reports. [JavaScript](internal/app/lambda/js) resolves and runs modules; [metadata](internal/app/lambda/strategies) describes the authoring contract, not the strategy implementations.

## State ownership

The [provider cache decision](docs/adr/0002-provider-cache-boundary.md) separates hot runtime state from order and balance history. Provider changes can become visible in memory before a persistence failure is logged. A successful control-plane read is not proof of durable storage.

Use [gateway operations](docs/operations.md) for restart and database recovery. The [shared control-plane contract](../docs/control-plane.md) defines client-visible behavior.
