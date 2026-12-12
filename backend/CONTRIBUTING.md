# Gateway contributions

Run commands in `backend/`. Apply the [shared rules](../CONTRIBUTING.md) and [package boundaries](ARCHITECTURE.md#boundaries). Keep reusable logic out of command packages. Format handwritten Go with `gofmt` and `goimports`.

## Schema and storage

Pair versioned changes under [migrations](db/migrations) with matching up/down files using the next sequence. Keep the [embedded source](db/migrations/embed.go) aligned with the files: gateway startup and the migration CLI can use different sources. The external `migrate` CLI is only needed for scaffolding, e.g. `migrate create -ext sql -dir db/migrations -seq add_orders_table`.

Update [queries](internal/infra/persistence/postgres/sql), migrations, generated bindings and persistence tests together. Run `make sqlc` after changing SQL; inspect its diff rather than editing [generated Go](internal/infra/persistence/postgres/sqlc) directly. [sqlc.yaml](sqlc.yaml) owns mappings.

For a new cache, document its source of truth, write path and restart behavior. Persist before exposing changes or make the two atomic. Include hit/miss instrumentation and dashboard coverage.

## Runtime changes

- Keep route changes, trading state transitions and fan-out deterministic. Check ordering, cancellation, backpressure and subscriber cleanup against [event delivery](docs/event-lifecycle.md).
- Preserve decimal limit decisions and their failure reasons across startup, HTTP and runtime checks. Keep validation separate from caller-initiated actions.
- Changes to canonical payloads must preserve wire names and independent clones. Exercise reuse with nonempty data and check metric attributes used in [dashboards](docs/dashboards).
- Keep [example](config/app.example.yaml) and [CI](config/app.ci.yaml) configuration aligned with required inputs. Use deterministic test values.

## Verification

For backend code changes run `make lint && make test` with golangci-lint and Docker available. `make build` produces the binaries. The strategy merge gate additionally runs `make coverage` (70% overall; requires `bc`). See the [Makefile](Makefile) for exact invocations.

Keep unit tests beside the code and shared fixtures in [test utilities](internal/testutil). Cross-package database contracts run in [tests/contract](tests/contract). For SQL, migration or repository changes, run `go test ./tests/contract/persistence -count=1 -race -v` before the PR and confirm the store test actually ran: a setup error after container creation can exit successfully without running it. Exercise both migration directions on a disposable database.
