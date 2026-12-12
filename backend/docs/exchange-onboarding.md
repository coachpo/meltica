# Exchange onboarding

> **读取时机**：接入场所或修改流订阅、订单簿、鉴权与回报前。
> **适用路径**：`backend/internal/infra/adapters/**`、`backend/internal/app/provider/metadata.go`、`backend/internal/app/provider/registry.go`

## Discovery and identity

Register both the factory and discoverable metadata. Keep venue endpoints separate from public capabilities and settings; the control plane builds its forms from the [adapter schema](../internal/app/provider/metadata.go). A factory alone is not enough for discovery. Respect provider aliases and nested configuration, apply defaults, and reject a missing event pool.

Seed instruments before routing. Refresh canonical-to-venue and reverse mappings together; reuse them for subscriptions, snapshots and orders. Keep the subscription envelope when a payload omits the instrument. Include the provider in diagnostics so aliases remain distinguishable.

## Streams and books

Subscribe and unsubscribe dynamically on live connections. Use one connection per stream type unless the venue multiplexes channels. Identify public/private endpoint boundaries and heartbeat formats before sharing connections. Serialize and pace control frames within venue limits and use exponential backoff on retries.

Check the [Binance Spot stream contract](https://github.com/binance/binance-spot-api-docs/blob/master/web-socket-streams.md) and [OKX WebSocket guidance](https://www.okx.com/docs-v5/en/) for heartbeat and sequence rules. Binance uses WebSocket control frames; OKX text feeds expect plain-text heartbeats. Do not transfer a venue’s sequence assumptions to another.

Emit complete books, never raw deltas. Seed the [assembler](../internal/infra/adapters/shared/orderbook_assembler.go) from a sequenced REST snapshot or the venue’s initial WebSocket snapshot. Preserve pre-seed updates at the adapter boundary. Discard stale updates; on a gap or failed integrity check, resynchronize before replaying applicable diffs.

## Trading support

Advertise trading only with a working order path and authenticated private updates. Respect venue increments, precision, size limits, minimum notional, order types and time in force. Preserve client and venue identities through [orders](../internal/domain/schema/order.go) and [execution reports](../internal/domain/schema/event.go).

Check REST and stream authentication separately. Start private feeds only with complete credentials, re-authenticate on reconnect, seed balances before applying updates and deduplicate overlapping channels. Normalize order states before publication. Verify with the [adapter acceptance plan](adapter-e2e.md).
