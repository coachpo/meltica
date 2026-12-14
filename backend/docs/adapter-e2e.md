# 交易所适配器与策略的组合验收

> **读取时机**：选择场所适配器与策略交互的验收场景前
>
> **适用路径**：`backend/internal/infra/adapters/**`、`backend/internal/app/lambda/core/base.go`

在 `backend/` 运行 `go test -count=1 -race ./internal/infra/adapters/... ./internal/app/lambda/runtime`、`make lint` 和 `make build`。各场所差异用表驱动用例核对。现有[网关回归](gateway-e2e.md#当前证据)覆盖下列分段行为，但不能相加为一次完整交易会话。

组合验收需要独立的连接、策略和能受控推送行情、账户事件并断开的测试场所。使用封闭传输和可丢弃的数据库，按同一连接、策略归属与订单号核对。修改对应链路时选择相应行，改公共投递时全查。

| 变更 | 已有分段证据 | 同一会话仍未验证的判据 |
| --- | --- | --- |
| 行情流和盘口 | [Binance 本机流](../internal/infra/adapters/binance/streams_test.go)核对成交、报价和完整快照 | 启动后同一策略收到三类事件及完整订单簿 |
| 派单和回报 | [脚本与封闭场所](../internal/app/lambda/runtime/event_flow_test.go)核对标的、指令与回调 | 经交易适配器提交的订单到达测试场所，策略收到正确映射的各阶段回报 |
| 账户更新 | [余额初始化和增量](../internal/infra/adapters/binance/streams_test.go)核对事件出口 | 初值及后续变动在场所、网关快照和策略读取中一致 |
| 断线和认证 | [OKX 本机私有流](../internal/infra/adapters/okx/streams_test.go)核对重认证、订阅恢复、部分成交及余额 | 强制断线后同一策略恢复私有事件及订单处理，无重复记账或派单 |
