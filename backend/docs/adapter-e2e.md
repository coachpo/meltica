# Adapter acceptance

> **读取时机**：选择场所适配器与策略交互的验收场景前。
> **适用路径**：`backend/internal/infra/adapters/**`、`backend/internal/app/lambda/core/base.go`

Cover venue-specific cases with table-driven tests. In `backend/`, run `go test ./internal/infra/adapters/...` for the local fixtures, `make lint` and `make build`. These checks do not demonstrate a complete trading session. The end-to-end scenarios below require an isolated provider, a strategy and a venue test fixture that can emit controlled updates and disconnects.

| Change | Required evidence | Current result |
| --- | --- | --- |
| Market streams and book assembly | A strategy receives trades, tickers and a full book after startup. | Unverified: no end-to-end feed fixture recorded. |
| Order submission and execution reports | A test order reaches the test venue and the strategy receives correctly mapped state transitions. | Unverified: no controlled order session recorded. |
| Account updates | The initial balance and subsequent updates agree with the venue fixture and cache. | Unverified: no account fixture run recorded. |
| Reconnect and authentication | Force a test disconnect; private updates and order handling must recover without duplicate effects. | Unverified: no reconnect session recorded. |
