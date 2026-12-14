# 系统架构

## 单元与边界

| 单元 | 拥有什么 | 边界 |
| --- | --- | --- |
| [网关](backend/README.md) | 控制 API、来源快照和注册表、执行与风控、行情归档、仿真及持久化 | 一个进程独占该库的交易写入权；不能让第二个进程共享写入同一策略目录 |
| [操作台](frontend/README.md) | 操作员视图、草稿、审阅和授权交互 | 浏览器只调用网关 REST，不读注册表目录、不直连交易所、不用界面状态做最终风控 |

## 数据流

```text
Git 仓库 ── 显式同步 ── PostgreSQL 来源快照 ── 审阅登记 ─┐
浏览器 ── HTTP / NDJSON ── 网关 ── 单写者 ── 注册表目录 ←┘
                           │
公开 REST / WS ── 行情源 ──┼── 归档 ── 历史时钟 ─┐
                   └───────┼──────── 实时时钟 ─┴─ 本地仿真与报告
                           │
行情 / 账户回报 ── 适配器 ──┼── 持久事件 → 账本 → 订阅策略
交易所现货接口 ← 连接派发 ←─┼── 资金复核 ← 订单准入 ← 运行实例
内部划转接口   ← 账户专用通道 └── 核对与确认 ← 操作员
```

GitHub 和第三方仓库只负责分发。同步保存一份可替换快照，登记把选定字节、来源与别名作为独立事实交给网关，刷新从网关注册表构建运行目录。实例按实际哈希恢复，不经当前别名或远端查找。

PostgreSQL 保存来源与最近成功的快照、动态定义、订单归属、资金动作、风控检查点、事件、行情和仿真报告。已登记源码、清单与启动配置另存；三者必须协同恢复。账户回报先持久化并更新账本，再尽力通知匹配的实例。历史事件重投不代表一笔新的市场机会。遥测在进程外采集，不能参与下单决策。

公开行情源不经账户连接。仿真与真实网关共享脚本契约，不共享持仓、订单、余额、时钟或下单能力。试运行仍依赖网关连接，只记录信号，不生成模拟成交。人工划转和现货准入共享来源账户占用校验，不共享自动执行策略。

## 契约与专题

- [术语](docs/glossary.md) · [控制与恢复契约](docs/control-plane.md) · [OpenAPI](frontend/frontend-api.yaml)
- [Git 策略市场与来源格式](docs/strategy-marketplace.md) · [脚本契约](docs/strategy-authoring.md)
- [策略生命周期](docs/strategy-runtime.md) · [订单准入、归属与对账](docs/order-safety.md) · [账户内部划转](docs/transfers.md)
- [标的覆盖与行情归档](docs/markets.md) · [回测、模拟盘与图表口径](docs/simulation.md)
- [运行手册](docs/operations.md) · [控制台端到端验收](docs/control-plane-e2e.md) · [行情和仿真验收](docs/market-lab-e2e.md)

## 决策记录

[源码决定模块身份](docs/adr/0001-source-owned-metadata.md) · [隔离时钟与账户](docs/adr/0003-simulation.md) · [写入以已审阅状态为条件](docs/adr/0004-reviewed-control.md) · [分发与执行分离](docs/adr/0005-strategy-sources.md) · [单一策略清单](docs/adr/0006-registry.md) · [订单归属独立于实例名称](docs/adr/0007-order-origin.md)
