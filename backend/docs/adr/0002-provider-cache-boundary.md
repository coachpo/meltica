# Keep provider state hot, not account history

Provider state and routes are read frequently during control-plane and subscription operations. Order, execution and balance histories can grow much larger.

Keep provider state in memory and restore it from persisted snapshots. Read order and balance history from PostgreSQL rather than maintaining another full in-memory copy. This avoids duplicating those datasets and gives up a cache for historical reads.

A [stored balance](../../internal/infra/server/http/provider_handlers.go) is a snapshot. An empty history does not establish a zero balance. [Order admission](../../../docs/order-safety.md) requires current account evidence, not this cached view.
