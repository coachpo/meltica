# 网关脚本契约

> **读取时机**：编写第三方策略，或调整网关元数据、脚本回调、时钟与运行接口之前
>
> **适用路径**：`backend/internal/app/lambda/js/**`、`backend/internal/app/lambda/strategies/**`；独立脚本按主题

本页通用部分适用于契约 1 和 2。契约 2 增加显式报价和十进制配置；按修订声明精确绑定，不让契约 1 的脚本在升级后自动获得新接口。

## 模块与实例

交付一个独立的 JavaScript 文件，导出对象 `module.exports = { metadata, create }`。可执行的完整例子见[仿真限价探针](../scripts/fixtures/limit-once.js)。文件在 Goja 内运行，不是 Node.js 模块；不依赖文件系统、网络、外部 source map、包加载器或浏览器事件循环。发行契约版本写在[来源清单](strategy-marketplace.md#发布格式)，不要靠修改脚本头部给原修订补声明。

- `metadata` 需要策略名、1–80 个字符的 `displayName`、非空的 `events`，可以说明 `description` 和 `config`。本地上传需要有效的 `tag`。来源登记按清单中的修订版本标识，必须与模块名称匹配。使用[无歧义名称](strategy-runtime.md#清单目录与固定版本)。
- 配置字段使用唯一的非空 `name`、非空 `type`，可带 `required`、`description`、有限的 JSON 默认值。默认值供界面使用，不假定所有调用者都会填齐可选值。网关为缺失的 `dry_run` 提供安全默认值；显式声明时类型为 `bool`，不能将默认值设为 false。不要传入凭据。详细边界见[元数据校验](../backend/internal/app/lambda/strategies/validation.go)。
- `create(env)` 在每个实例自己的 VM 内返回一个处理器对象。使用 `env.config`、`env.metadata`、`env.events`、`env.helpers` 和 `env.runtime`。初始化时尚未绑定实时交易环境，不要在顶层或初始化时派单。顶层语句在登记校验、刷新和实例装载时都可能执行；保持元数据稳定，不依赖当前时间或随机数来确定身份。
- 来源同步和登记审阅不运行程序。**本地上传预览会执行**模块初始化。运行时没有提供通用进程隔离或每个脚本的独立资源配额；即使哈希和语法通过，也只登记经过审阅、可以信任的代码。

## 回调与状态

按静态 `metadata.events` 声明需要的订阅。处理器可省略不关心的回调。第一、二、三个参数分别为上下文、事件、载荷；仿真上下文为 `null`。事件的 `provider`、`symbol` 等键和载荷字段以[事件定义](../backend/internal/domain/schema/event.go)为准，不把账户币种当作当前交易对。

| 订阅 | 回调 |
| --- | --- |
| `Trade` | `onTrade`，第四个参数为数值价格；原始价格和数量用载荷中的十进制值 |
| `Ticker`、`BookSnapshot`、`KlineSummary`、`InstrumentUpdate` | `onTicker`、`onBookSnapshot`、`onKlineSummary`、`onInstrumentUpdate` |
| `ExecReport` | `onOrderAcknowledged`、`onOrderPartialFill`、`onOrderFilled`、`onOrderCancelled`、`onOrderExpired`、`onOrderRejected`。拒单回调还有第四个原因参数 |
| `BalanceUpdate`、`RiskControl`、`Extension` | `onBalanceUpdate`、`onRiskControl`、`onExtensionEvent` |

不同实例不共享运行状态，一个 VM 内的调用串行。跨连接处理时声明处理器的 `wantsCrossProviderEvents` 布尔值或函数，按实际事件连接与标的分别保存窗口、冷却和报价状态。不要长期持有事件对象或用第一个配置标的代替当前行情。避免阻塞、无限循环和密集日志；实例停止或更换时旧 VM 中的计数不会保留。

## 时间与订单

- 用 `helpers.log` 记录必要的非敏感诊断；`console` 不承担持久记录。时长设置声明为 `duration`，交给 `helpers.durationMs(value)`。数字是毫秒，`1m30s` 为 90 秒。非负和必填校验取决于实际固定版本声明，见[统一解析器](../backend/internal/app/lambda/strategies/duration.go)。`helpers.sleep` 会推迟后续回调；实时实例等待，仿真推进虚拟毫秒钟。
- 用 `runtime.providers()`、`selectProvider(seed)`、`isTradingActive()`、`isDryRun()` 及 `getMarketState()` 核对运行环境。行情读取器包括 `getLastPrice()`、`getBidPrice()`、`getAskPrice()`。不可用的价格不能当作有效零价。运行中不等于私有通道就绪或下单可接受。
- `runtime.submitMarketOrder(provider, side, quantity, symbol?)` 与 `submitOrder(provider, side, quantity, price, symbol?)` 使用已配置范围。用明确的 `buy` 或 `sell`、十进制数量和按标的对齐的价格。检查同步抛错与后续回报，不能把调用成功当作成交。试运行不产生交易所回执；不要等不存在的成交来释放计数。
- 用 `runtime.openOrderCount(side)` 获取当前实例归属、连接、标的与方向的实际未结数，包含未知结果；不能以启动后本地提交次数替代。旧定义的订单不转给同名新定义。处理账户级风控与连续性时遵守[订单边界](order-safety.md)。
- [本地仿真](simulation.md)有独立时钟、固定种子和账户。`isDryRun()` 为假也可能只是允许本地模拟下单。仅仿真使用的接口先以 `runtime.isSimulation?.()` 检查，再调用 `getInstrument()`、`getAccount()`、`getOpenOrders()`、`placeOrder(intent)` 和 `cancelOrder(id)`。仿真可返回本地订单 ID；网关实时提交接口不保证提供它。正量闭合分钟线可以向订阅 Trade 的脚本提供收盘代理事件，不代表当时的逐笔路径。

## 契约 2 的显式报价

通过 `runtime.quotePrices(reference, distance?, level?)` 获取一对候选委托价格。该函数没有下单副作用。从交易事件用十进制文本 `trade.price`，补单用 `report.avgFillPrice`。传 `"mid"` 时使用同一份有效盘口的最佳买卖价中点；调用时必须已进入有连接与标的的回调。不要先对 JavaScript 数值做乘法再对结果取整。

| 参数或返回字段 | 语义 |
| --- | --- |
| `reference` | 正十进制字符串或 `"mid"`。精确中点来自未转为二进制浮点的买卖价 |
| `distance`、`level` | 省略偏移为零。百分比写成 `"0.5%"`，基点写成 `"50bps"`；层数是正整数，默认 1。总偏移量为基准价乘有符号偏移比例再乘层数 |
| `base`、`buy`、`sell` | 十进制文本。基准价不取整。先算出两侧的目标价，再向外对齐：买价不高于基准价减偏移量，卖价不低于基准价加偏移量。没有合规正价的一侧返回空字符串，不能提交 |

例如基准价 100、偏移 50 基点、步长 0.1，得到 99.5 和 100.5；成交均价 100.125、无偏移、步长 0.25，得到 100 和 100.25。用返回的 `base` 比较后续信号，避免再次读取不同盘口。在新脚本的配置中，用 `decimal` 类型声明十进制设置。表单发送文本；已有数值设置仍能读取，但已经由调用方转成浮点数的输入不能恢复丢失的有效位。数值范围见[统一解析和价档计算](../backend/internal/domain/market/pricing.go)。

实时实例从本次回调所指运行连接的标的目录读取步长，不使用同名市场、显示小数位数或另一个交易所的条款。中点还须核实提供盘口的流代次和已配置的价格时效；后来一笔成交不能刷新旧盘口。仿真使用该场次固定的标的、适用价档和按半价差构造的双侧价格，不读取实时连接。没有正步长、无法取得有效中点、档位冲突或两侧均不可报价时会抛错；等待新数据或查明条款，不用猜测价格替代。

该接口只完成价格计算。数量、最小金额、方向、可用额与交易资格仍由[准入检查](order-safety.md)或[本地撮合](simulation.md)独立判断。直接调用 `submitOrder` 不会自动修正未对齐的价格。

发布前按[来源格式与校验](strategy-marketplace.md)核对原始字节，再用隔离注册表、合成行情和公开数据验证实际回调、拒绝及恢复。接口差异见[实例桥](../backend/internal/app/lambda/js/strategy.go)与[仿真桥](../backend/internal/app/lambda/js/sandbox.go)。
