# 网关本地验收

范围包括启动、迁移、连接、账户交接、风险与内部划转，不把协议替身视为真实账户验收。控制台与公开行情场景各自记录在[控制台验收](../../docs/control-plane-e2e.md)与[行情验收](../../docs/market-lab-e2e.md)。

## 执行层

在 `backend/` 运行。基础测试使用独立 PostgreSQL、临时策略目录、本地 Git 仓库、环回服务器和注入的封闭传输。允许修改临时数据库及本机测试连接；不得通过这些命令访问真实账户。若 Docker 无法启动，数据库场景未通过。改迁移、SQL 或运行恢复时跑前两组；改交易、账户、订阅或风控跑后三组。跨边界时运行全部与 [TS-01](../CONTRIBUTING.md#验证)。

```bash
go test -count=1 -race ./cmd/migrate ./cmd/gateway ./internal/testutil/testpostgres ./internal/app/catalog ./internal/domain/marketplace ./internal/infra/gitmarket
go test -count=1 -race ./internal/infra/persistence/postgres ./tests/contract/...
go test -count=1 -race ./internal/app/lambda/... ./internal/app/dispatcher ./internal/app/provider
go test -count=1 -race ./internal/app/risk ./internal/app/spot ./internal/app/ledger ./internal/app/transfer ./internal/app/spending
go test -count=1 -race ./internal/infra/adapters/... ./internal/infra/server/http ./internal/infra/bus/eventbus
make lint && make vet && make build && make test && make coverage
```

## 当前证据

2026-12-13 至 14 日 UTC 未提交工作树，Linux ARM64 一次性容器、Go 1.25.14、Git 2.47.3、Docker 与 PostgreSQL 16。没有对应的已提交通过版本。以下场景由 `make test` 全模块竞态测试实际执行，退出 0；36 个测试包通过，18 个包没有独立测试。使用 `-race -count=1 -timeout=30s -p 4`。`make lint`、`make vet`、`make build`、`make build-linux-arm64` 均退出 0。`make coverage` 退出 0，跨包合并 15,926 / 19,682 条语句，80.917%。`go mod verify && go mod tidy -diff` 退出 0，`make sqlc` 前后 15 份输出字节一致。

| 场景 | 证据和判定 |
| --- | --- |
| 隔离 | [并行夹具](../internal/testutil/testpostgres/database_test.go)核对迁移版本及 dirty 状态，四个库可同时插入相同的唯一连接名并读回各自的适配器。迁移命令另有空库往返验证 |
| 目录收缩 | [真实 PostgreSQL 的筛选与翻页](../internal/infra/persistence/postgres/market_test.go)核对同名跨市场、退市、包含旧标的和极大偏移。页内无结果时仍返回正确的筛选总数，不伪造标的 |
| 无参数写入 | [连接、实例、模块和标签](../internal/infra/server/http/boundary_test.go)核对冲突字段不启停、不删除、不改变审阅版本；空正文与空对象保留正常行为和基线限制。[本地 Git 夹具](../tests/contract/console/registry_test.go)证明正文 `null` 不等于没有正文，仍可用同一版本移除；[仿真与任务](../internal/infra/server/http/simulations_test.go)核对错误请求不撤销模拟订单、不停止场次 |
| 连接多步操作 | [真实存储与指定阶段故障](../internal/infra/server/http/provider_progress_test.go)：核对首次保存失败、设置保存后启动未受理或提交未决；停三项时中途失败、先未决再失败以及断连后持久化异常。按实际写入顺序核对重启意图、运行状态、原实例归属和未处理项。浏览器回执、权限与草稿另见 [TC_023](../../frontend/tests/TC_023_provider_lifecycle.test.ts) |
| 迁移与重启 | [迁移往返](../cmd/migrate/main_test.go)核对 17 → 16 → 17 → 0 → 17 和非 dirty；[实际两次启动](../cmd/gateway/bootstrap_test.go)核对固定版本不漂移、动态连接不擅自上线，失效订阅不重新激活。正常停机、持久引用损坏和恢复锁未决均要求原库除观察连接外无残余会话；按 PostgreSQL 退出时序在独立事务中限时观察。启动失败另查清理结果 |
| 回放结束 | [合并回调](../internal/app/archive/archive_test.go)与[HTTP 输出](../internal/infra/server/http/replay_test.go)验证取消发生在读取结束、最后一个观测和缺口之间时不能确认完成；原文、压缩导出和定速回放分别检查 |
| 仿真报告 | [两种运行方式与响应格式](../internal/infra/server/http/simulations_test.go)核对普通 JSON、HTTP gzip 与按需返回的 gzip 文档。运行时只读当前快照，结束后读取同一份保存结果。[大报告实测](../../docs/market-lab-e2e.md#大报告的读取) |
| 策略来源 | [真实临时 Git](../internal/infra/gitmarket/commit_test.go)、[订阅与事务](../internal/infra/persistence/postgres/strategy_sources_test.go)、[登记](../internal/app/lambda/js/registration_test.go)和[控制入口](../internal/infra/server/http/strategy_sources_test.go)验证旧快照保留、同源并发冲突、变更前提、其他发布者同名被拒、未知契约隔离以及受保护的本地编辑。来源与已登记脚本双入口核对单段、跨段及超界响应，分段可切进 UTF-8 字符。无凭据和私库依赖 |
| 跨对象替换 | [恢复测试](../internal/infra/server/http/restore_postgres_test.go)验证明确回滚后恢复原定义，订单外键和原归属仍可查；[实例测试](../internal/app/lambda/runtime/revisions_test.go)覆盖换策略后停止、显式刷新及同名重建 |
| 恢复回执与写入权 | [存储层](../internal/infra/persistence/postgres/store_test.go)核对 PostgreSQL 已提交、已中止、仍未决、连接不可用及旧进程等待连接时失去写入权；另验实例、连接、路由的六种旧写入都被拒绝，摘除或重新注册路由时失权也不会触发旧实例重启；[启动](../cmd/gateway/bootstrap_test.go)不跨过未决事务。[闭环请求](../internal/infra/server/http/restore_uncertain_test.go)模拟本机实际提交后仍收不到确认，核实不误启旧定义、不覆盖数据库、不释放未决扣款且仍可读台账、紧急停单 |
| 备份未决时核对原单 | [配置中的封闭账户](../tests/contract/console/recovery_test.go)在整份恢复提交回执丢失后仍可查证已归档的未决订单。两次核对返回同一原单 ACK，另一个未确认订单仍占用。动态连接没有自启，停单及配置冻结不解除 |
| 单项写入与独立会话 | [启动回执试验](../internal/infra/server/http/restore_uncertain_test.go)核对实例已提交、连接异步返回、冻结后无后续配置与划转写入。未受影响对象仍可停止。[订阅](../internal/app/provider/uncertain_test.go)区分确定失败和未决时的多连接回退，[策略](../internal/app/lambda/runtime/uncertain_test.go)核验旧定义不会自动重启，[手工划转](../internal/app/transfer/service_test.go)核验末次核对不跳过新出现的占用、已派发的回执不丢失 |
| 订单许可 | [准入](../internal/app/risk/pretrade_test.go)、[停单](../internal/app/risk/gate_test.go)、[控制边界](../internal/infra/server/http/risk_control_test.go)覆盖相等与越界、等待过期、冷却、旧审阅、重启锁存、紧急停单绕过阻塞的恢复事务。失效许可不能再发出订单 |
| 账户故障 | [本地订单链路](../internal/app/spot/coordinator_test.go)与[账本](../internal/app/ledger/ledger_test.go)覆盖 BEGIN 失败、提交回执丢失、错误交易所单号、多次乱序回报、认证核对、重放补费与掉线恢复。两段 0.4 与 0.6 成交分别计费，重复回放不再次增仓 |
| 异常接管与重投 | [实际启动重投](../internal/app/spot/recovery_test.go)核对退役后未绑定回报不自证、同来源占用不释放、核对后错误候选进隔离而正确成交只记一次；[事务屏障](../internal/infra/persistence/postgres/order_store_test.go)另验在途事务阻止接管、失去独占会话后普通连接拒绝七条写路径、继任者恢复前后拒绝和放行 |
| 资金划转 | [HTTP 与 PostgreSQL](../internal/infra/server/http/transfers_test.go)并发 12 次确认同一请求，替身写调用 1 次；原请求核对不重发。未知扣款阻止同来源同币种新划出，独立来源、原单重读不受同一占用误阻 |
| 账户变更前的影响 | [关联审核](../internal/infra/server/http/transfer_review_test.go)核对 201 笔、等量换单、其他别名、手动关闭但保留历史、无认证历史与读取失败；拒绝时无停止、配置修改或账户请求。另验[旧网关失权](../internal/infra/server/http/transfers_test.go)不占用，[提交中断](../internal/infra/persistence/postgres/transfer_impact_test.go)不能读成空集，其他别名可读 |
| 连接和事件 | [适配器](../internal/infra/adapters)与[事件测试](../internal/infra/bus/eventbus)验证订阅、重连、账本先行、积压驱逐、交付标记丢失。封闭交易所响应不验证线上的签名接受性或到账状态 |

## 连接目录和状态

2026-12-13 UTC 未提交工作树，Linux ARM64 临时容器，Go 1.25.14。独立数据库、未设置交易所凭据、划转功能关闭。按[本地联调](../../docs/operations.md#本地联调)启动后，分别创建 Binance Spot 和 OKX Spot 的仅公开连接，将本次 `instrument_refresh_interval` 设为 `20s`，启用连接，选定 BTC-USDT，等待至少两次目录发布。重启后再显式启动，结束时逐项停止。

- 两次实测，Binance 为 1,393 个标的，BTC-USDT 价格步长 0.01000000、数量步长 0.00001000；OKX 为 1,253 个，分别 0.1、0.00000001。数量是当次交易连接的可见目录，不是[行情归档覆盖](../../docs/markets.md#品类覆盖)。每次均核对同一配置版本下的两份不同目录版本。生产预览在 [1440](../../docs/screenshots/connection-binance-1440.jpg)、768 和 [390](../../docs/screenshots/connection-okx-390.jpg) px 复核选择与刷新，更新后仍定位相同标的。
- 配置了公开连接不等于能收私有回报。两组 `credentialsConfigured` 和 `executionReady` 都为 false。停止后摘要不计在线标的，详情可查看同版本的缓存目录。两次结束后订单、私有成交、划转和常驻策略实例数均为零。私有流变化另用封闭响应测，不通过公开联调推断。
- [摘要基准](../internal/infra/adapters/binance/catalog_test.go)调用一个 Binance 适配器的内存目录，不启动行情连接，不含 HTTP、数据库和目录构建。固定 1 个逻辑 CPU、每个标的两个精度指针、5 次各 350 ms 取中位。32 个合成标的由 7,387 降至 375.2 ns/op，分配 9,584 → 568 B/op；2,048 个由 628,441 降至 402.3 ns/op，541,552 → 568 B/op、4,106 → 6 次分配。原操作为获得数量克隆并排序全部记录。结果不表示完整页面载入或下载耗时。

```bash
go test -run '^$' -bench '^BenchmarkProviderSummary$' -benchmem -count=5 -benchtime=350ms -cpu=1 ./internal/infra/adapters/binance
```

## 实时链路与停单

[网关负载基准](../cmd/gateway/flow_bench_test.go)每次使用独立 PostgreSQL、独立脚本清单和只在进程内存在的 [封闭场所](../cmd/gateway/flow_venue_test.go)。不用交易所密钥。它从适配器已经解析出的公开成交开始，经过共享发布器、分发器、真实 outbox、投影、内存扇出、Goja、风控和账户级检查，直到最后确认后的**本地**派发。用自己的测试成交报告模拟未成交到期，不发送订单。不含公网传输、交易所撮合、市场深度订阅、真实账户响应或生产服务水平。

从仓库根执行。只需跑通程序时在 `backend/` 直接运行下方 `go test`，省略 `MELTICA_ARCHIVE_SAMPLE` 会使用 50,000 条明确生成的输入，不能与下文公开样本混报。复现公开样本须先按[聚合成交上限](../../docs/market-lab-e2e.md#聚合成交上限与分次成交)在隔离网关中完成归档。以下 Node 命令只读，逐页与回放互校；基准不连接这个网关或复用其数据目录。

```bash
(
set -eu
sample=$(mktemp)
trap 'rm -f -- "$sample"' EXIT
node --input-type=module >"$sample" <<'NODE'
import assert from 'node:assert/strict';
import { checkReplay, inputDigest } from './scripts/archive-evidence.mjs';
const request = async path => {
  const res = await fetch('http://127.0.0.1:8880' + path, { redirect: 'error' });
  assert.equal(res.status, 200);
  return path.startsWith('/markets/replay') ? res.text() : res.json();
};
const window = { key: 'binance:SPOT:BTCUSDT', feed: 'aggTrades',
  from: 1797045133526, to: 1797073448633 };
const items = [], digest = inputDigest();
const proof = await checkReplay(request, window, p => {
  digest.record(window.feed, p);
  items.push(p);
});
assert.deepEqual(proof.archiveGaps, []);
assert.equal(items.length, 250000);
assert.equal(digest.finish(), 'sha256:6bdb5e3c199d97f3b669b4b96d41cb999c237283543785dde02bdd5e4b54a0f8');
process.stdout.write(JSON.stringify({ ...window, items, gaps: [] }));
NODE
export MELTICA_ARCHIVE_SAMPLE="$sample"
cd backend
go test ./cmd/gateway -run '^$' -bench '^BenchmarkGatewayFlow$/^(solo|multi|slow|mixedBurst)$' \
  -count=1 -cpu=4 -benchtime=3x -benchmem -timeout=300s -v
go test ./cmd/gateway -run '^$' -bench '^BenchmarkGatewayFlow$/^(steadyHalt|mixed|mixedHalt)$' \
  -count=1 -cpu=4 -benchtime=36x -benchmem -timeout=480s -v
)
```

一次迭代对应一秒输入。看指定迭代数的 `FLOW-us`，不要把 Go 自动做的一次校准当成独立轮次。Linux ARM64 上用 Go 1.25.14、4 个逻辑 CPU、PostgreSQL 16、主池最多 16 个连接。普通 Event 池和每个订阅长度均为 8,192，连接事件通道 2,048，8 个扇出 worker。使用网关默认风控参数，不设置额外时效。订阅队列按实际积压占用内存；配置选择要同时考虑慢实例数，普通槽位占用不能表示全部在途对象。

| 场景 | 输入与核对 |
| --- | --- |
| `solo`、`multi`、`slow` | 在 25 万条中按毫秒找到成交数最多的滚动一秒，开始于 1797063187750，833 条，前 100 ms 有 521 条。重复这一秒，保留同毫秒顺序、量价与事件间隔，绝对时间平移。分别 1、8、8 个实例，最后一组有一个实例每条回调额外等待 4 ms。用于构造尖峰，**不是**说线上连续每秒都有这种流量或聚合成交就是适配器的原始逐笔 |
| `steady`、`steadyHalt` | 8 个实例，每秒均匀发 100 条，量价取自样本开头。长时复核使用 `-bench '^BenchmarkGatewayFlow$/^steady$' -benchtime=375x -timeout=650s`，跨过五分钟去重窗口。基准记录的序号、时间数组也占用进程内存 |
| `mixed`、`mixedHalt`、`mixedBurst` | 前两者使用均匀输入，第三者重复峰值秒。同时[在同一主池](../cmd/gateway/flow_pressure_test.go)对独立标的每秒单条写入 50 次、读 5 页本地订单、读一页最多 5 万条行情、完整下载并校对两份先前已保存报告的 gzip 字节，每 10 秒启动一轮 25 万点本机回测并等保存完成。使用公开夹具和固定测试条款。未模拟公网重连，回放下载另见[导出验收](../../docs/market-lab-e2e.md#浏览器导出和回放取消) |
| `halt`、`slowHalt` 及其他停单组 | 在同一条稀疏下单路径已经持久准备、尚未确认派发时，从环回 HTTP 请求人工停单。核对锁存版本与回执，验证原委托最后的确认被拒，再取控制版本，以双版本显式恢复下一次试验。不允许任何一次本地派发。其余场景则要求派发、回报和原订单终态一一对应。严格检查每个订阅的收件总数，不把丢弃算作成功 |

[读数](../cmd/gateway/flow_stats_test.go)以微秒为单位，P50/P95/P99 按各自样本排序取上整秩，N=0 不表示零延迟。primary 从实际调用发布器到第一个脚本中的记录点，offeredToPrimary 从计划事件时刻到同一记录点，按序号配对，不相加分位数。dispatch 从输入的计划时刻到封闭场所最终确认。receipt 从本机到期回报的构造（绑定场所 ID 前）到投影、扇出和交付标记完成。publish 是每件所属的**整组**调用耗时。response 是发起停单到读取有效 HTTP 回执，latch 是进入持久化时的上界，deny 包括复核原请求被拒。drained/s 包含等所有订阅与回报排空；Go 的计时还等并发工作结束。每 50 ms 观察 Go 进程的堆、协程和 Linux RSS，包含测量端和启动读入的样本，不含独立数据库进程。

### 密集输入与超载

2026-12-13 UTC 未提交副本。每组 2,499 条、8 实例，在同一环境重复三次，主实例回调 P99 的中位数为逐件往返 3,495.049 ms、只合并交付标记 1,715.023 ms、合并入库并按成功集合合并标记 108.930 ms；含排空吞吐中位分别为 416.1、597.2、829.7 条/秒。这里比较[交接方式](event-lifecycle.md#持久化和回报)，尚未隔离慢队列。后续比较每批 8、16、32、64 件的上限，64 件能进一步缩短回调等待，但一组返回所需时间、停单回执尾延迟和单次未核实的范围增加，保留 32。不改变风险配置；没有设置基准达标线。

`-bench '^BenchmarkGatewayFlow$/^(slow|slowHalt)$' -benchtime=16x -timeout=320s` 是刻意超过一个订阅承载量的反例。原来普通池耗尽时，所有订阅均漏收公开成交。[隔离订阅](../internal/infra/bus/eventbus/subscription_test.go)后，两组中每个快实例均收到全部 13,328 条；按慢实例也须全收的严格检查仍退出 1，分别为 `slot 7: 11079/13328 observations`、`slot 7: 11078/13328 observations`。两组的 8 个订阅末序号都是 13,328。对照 48 笔封闭委托完成；停单组 48 次全部拒绝，HTTP 回执 P50/95/99 为 2.560/5.368/5.853 ms。这是队列溢出的边界，不能按“所有策略无损”验收。

同样的封闭基准在合并交接和隔离队列后：均匀输入 375 秒，8 × 37,500 次回调，1,103/1,103 次封闭派发，100.0 条/秒。发布到主回调 P50/95/99 是 2.691/5.428/9.497 ms（原 2.676/5.260/9.791）；计划时刻到最终确认 11.779/16.664/23.391 ms（原 11.378/16.571/20.955）。稳态派发尾延迟略升，不据此宣称任何负载都变快。初始 RSS 253,928 KiB 含读取输入，约 30 秒 68,024，约 300 秒 58,568，排空时 59,520；协程 33 → 34，普通通道与最大订阅积压峰值分别为 8/4。该样本不能排除更长运行或持续积压下的资源问题。

同版 `multi` 与 `halt` 各重复 36 次峰值秒。8 个实例均收到全部 29,988 条，分别约 832.2、832.6 条/秒。正常组主回调 24.997/87.126/100.190 ms，108 次本地最终确认 17.757/80.893/85.637 ms，回报 37.172/98.028/102.071 ms。停单组 108 次全拒，无派发，停单回执 2.211/4.346/6.231 ms。另在 11 秒慢实例组全部 9,163 条均交给各实例，最慢积压 7,218，33 次封闭派发，含慢队列排空 50.94 秒。

### 并发归档、仿真与下载

同一台 Linux ARM64 本机，各组独立测试库。表中 A 和 B 都有批处理与慢订阅隔离，只有 B 使用[新的曲线估值与范围读取](../../docs/market-lab-e2e.md#估值曲线和大页读取)。依次 A → B → B → A，每组 36 秒，分别运行 `mixed` 与 `mixedHalt`，都以 100 条/秒进入 8 个订阅。每次 3,600 条均已送达每个实例，同时完成 1,800 次归档写入，180 次订单页、36 次行情页和 72 次大报告读取，4 轮 250,000 条回测。下列每项是该场的 P50/95/99（ms），没有相加或混合分位数。最后确认或停单回执各 106 次，对照组必须实际通过封闭确认，停单组必须全部拦截。4 个回测样本不解释高分位，列其中位与最大。

| 版本 | 场景 | 主回调 | 最后确认或停单回执 | 行情页 | 大报告 | 回测 中位/最大 | 峰值 RSS KiB |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| A1 | 派发 | 2.187/6.000/13.282 | 9.530/16.982/21.357 | 74.777/93.974/97.506 | 13.691/26.775/29.935 | 2443.087/2492.375 | 1,029,600 |
| A1 | 停单 | 2.177/7.975/22.733 | 2.218/4.883/5.510 | 65.172/92.325/100.382 | 16.283/26.466/30.738 | 2480.782/2541.414 | 942,668 |
| B1 | 派发 | 2.187/5.716/11.345 | 10.107/17.290/19.568 | 74.475/88.261/89.613 | 18.253/24.503/27.142 | 1513.890/1622.809 | 827,620 |
| B1 | 停单 | 2.103/7.876/19.929 | 2.036/4.814/7.097 | 76.347/90.481/99.698 | 17.895/25.602/31.407 | 1516.683/1594.349 | 1,056,236 |
| B2 | 派发 | 2.066/5.116/11.449 | 9.755/15.702/17.122 | 76.081/88.188/94.879 | 17.789/24.032/26.484 | 1511.796/1541.941 | 951,200 |
| B2 | 停单 | 2.197/8.134/20.528 | 2.184/4.798/7.910 | 78.026/89.017/93.588 | 18.822/26.900/28.678 | 1541.524/1622.298 | 927,432 |
| A2 | 派发 | 2.073/7.259/16.029 | 10.206/18.051/25.380 | 77.419/103.654/107.186 | 18.227/26.744/34.005 | 2462.861/2551.678 | 940,788 |
| A2 | 停单 | 1.927/5.517/14.940 | 2.035/4.278/5.110 | 75.537/86.431/89.270 | 18.264/25.083/28.254 | 2441.825/2513.350 | 1,035,512 |

八场均退出 0。整轮累计分配（Go 每个输入秒的 B/op，含并发工作）从 539.6–568.4 MB 降为 340.6–355.1 MB，回测中位从 2.44–2.49 秒降至 1.51–1.55 秒。RSS 峰值没有一致降低。B 的停单回执 P99 较高，两次分别 7.097、7.910 ms，其中保存检查点的 P99 为 6.968、7.756 ms；A 的回执 P99 为 5.510、5.110 ms。没有把更快的回测描述成更快的停单，也未省略持久化或最终确认。这里的读数只覆盖本次机器、样本、并发度和迭代，未验证网络场所延迟。

原始整条链路与两项优化合并后另按同一组命令做了一次尖峰对照。三轮峰值秒 `mixedBurst` 每次合计 2,499 条，主回调 P99 为 1,064.862 → 86.327 ms，计划时刻到最后确认 P99 为 976.629 → 76.861 ms（仅 9 次），排空吞吐 718.5 → 830.9 条/秒。优先让实时积压排空时，三页行情的最慢值从 54.931 增至 78.960 ms，六次报告读取从 11.615 增至 20.573 ms。不能据此外推不同并发度、其他设备或持续超载的表现。

### 账户写入权复核后的回归

以上表格用于区分各项改造的影响；以下是账户台账写事务也要[核对独占会话](event-lifecycle.md#故障分界)后的同负载结果，仍是 2026-12-13 UTC 未提交副本。没有用旧版派单数据代表新增检查后的开销。此处“派发”只到封闭场所，不含公网。每行均为独立一轮、每项 P50/95/99（ms）。

| 负载 | 条数和实例 | 主回调 | 到最后确认 | 回报 | 停单回执 |
| --- | --- | ---: | ---: | ---: | ---: |
| 375 秒均匀 | 37,500 × 8 | 2.262/5.233/9.689 | 11.788/16.363/19.367 | 11.522/15.096/20.046 | — |
| 36 秒峰值 | 29,988 × 8 | 35.592/107.777/134.526 | 28.954/100.033/122.296 | 52.745/122.619/154.070 | — |
| 36 秒峰值停单 | 29,988 × 8 | 39.313/122.018/135.868 | — | — | 2.504/4.518/5.047 |
| 36 秒均匀停单 | 3,600 × 8 | 1.878/5.510/16.238 | — | — | 2.240/4.684/6.737 |
| 36 秒混合 | 3,600 × 8 | 2.229/5.943/12.034 | 11.650/16.936/20.322 | 11.466/17.460/23.509 | — |
| 36 秒混合停单 | 3,600 × 8 | 2.238/8.911/21.247 | — | — | 2.748/4.727/6.821 |

各场输入全收，均匀组 1,103 次、峰值组 108 次、混合组 106 次派发；三组停单均在最后确认拒绝，分别为 108、106、106 次，未产生派发。峰值吞吐含排空约 832.8 条/秒。相比上面合批和队列隔离后的 36 秒峰值，派发与回报的尾延迟增加；保留写入权复核，避免把旧进程仍能借到连接当成有权写账本。

均匀长测起始 RSS 275,312 KiB，30 秒 151,912，约 300 秒 150,088，结束时 153,440，协程 33 → 34。驻留量高于前次，不据此宣称内存下降或更长运行没有增长。混合派发及混合停单各完成 4 场 25 万点回测（中位 1,501.470 与 1,542.061 ms），RSS 峰值分别 1,095,776、896,956 KiB。两组各校对 72 份大报告，P99 分别 26.621、29.426 ms；各读 36 页行情，P99 为 89.451、94.250 ms。混合停单回执最大值 42.672 ms，不用较小的分位数代表上界。

同一峰值秒下的慢订阅，11 秒时每个实例收到 9,163 条，最大积压 7,192；16 秒时严格全收检查仍退出 1。两个压力组的 7 个快实例各收到 13,328 条、所有实例的末序号均为 13,328。只有慢实例分别收到 11,084、11,088 条，队列达到配置的 8,192。整次扇出失败及其他交接错误均为 0。对照 48 笔封闭确认，停单 48 笔全部拒绝，停单回执为 2.712/5.483/7.241 ms。

## 监控联调

按[本地指标链路](operations.md#本地指标链路)启用独立 Compose 项目。2026-12-12 使用本地 Collector、Prometheus 和 Grafana，通过两个无密钥的观察实例接收 Binance 与 OKX 公开成交。控制台看到两条运行连接；网关数据库累计记录 9,102 条 Binance、322 条 OKX Trade（含先前同库采集），账户订单及成交流水没有新增。运行时刻查询三个看板的 65 个面板，76 条 PromQL 均可解析并完成查询，58 条含有限数值。无私有数据不是零，不能声称所有面板都取得真实账户样本。

后续使用 Prometheus 3.17.0 的 `promtool test rules` 复查[概览](dashboards/Meltica-Overview.json)中的普通槽位使用率。将 4 个 Event 槽位、2 个可借、10 个活跃租约与另 4 个全空槽位合并，预期 25%，Event 池 50%；连同满载、空闲两组共六个判据均通过。此处复查的是表达式，非所有面板的重新采集。

另经本地 OTLP 发送受控观测：同名连接从私有会话 A 切换到仅公开，再切换到私有会话 B；两个余额面板先为 8/7，中间无样本，再为 3/2，旧序列仍在导出器中也未混入新会话。未执行远程采集、告警或故障转移。
