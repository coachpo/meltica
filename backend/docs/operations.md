# 网关运维

## 配置与启动

`-config` 优先于 `MELTICA_CONFIG_PATH`，再使用相对当前工作目录的 `config/app.yaml`。`make run CONFIG_FILE=…` 传入前者。加载[单份严格 YAML](../internal/infra/config/app_config.go)，注册表与专用 Git 配置路径相对于配置文件。开发配置、[staging 示例](../config/app.example.yaml)及 [CI 配置](../config/app.ci.yaml)用途不同；不要覆盖维护中的文件或把凭据写入示例。

- 在进程环境提供 `DATABASE_URL`，或仅在受限本地配置提供数据库连接串。两个值冲突会拒绝启动。命令不会自动把仓库的 .env 当成网关配置。网关令牌可通过 `MELTICA_API_AUTH_TOKEN` 设置，环境值优先。
- 只有 dev 可省略控制令牌。允许的来源须与浏览器发送的 `Origin` 完全一致（协议、主机及非默认端口），不能带路径。手动划转默认关闭；启用前要满足[账户和方向限制](../../docs/transfers.md)。默认开发环境不启动真实交易连接。
- 只有新的空目录才会初始化清单，既有非空目录丢失清单时须恢复，不能用扫描目录代替。详见[策略数据与私有来源](../../docs/operations.md#策略数据与私有来源)。首次启动核对日志和控制台中的实际版本、连接状态与风险锁。仅存在于快照的动态连接不会自行上线。配置中的连接先启动；与快照同名且同适配器时使用配置，名称仅大小写不同或同名异适配器会[阻止启动](../cmd/gateway/main.go)。重启后按[启动限额与实际风险状态](../../docs/order-safety.md)重新核对，不依赖上次运行中的临时限额。持久状态为运行且所需连接齐全的策略可能在控制 API 就绪前[恢复运行](../internal/app/lambda/runtime/resume.go)。正常关机保留运行意图，并不自动锁存停单；需要禁止新派单时先持久停单。停单锁不阻止脚本运行；需要实例保持停止时，停机前须逐实例停止并读回。
- 同一数据库只允许一个网关持有[会话级写锁](https://www.postgresql.org/docs/16/explicit-locking.html#ADVISORY-LOCKS)。连接池和独占会话需要可用的数据库连接。检查写入权失败时停止新操作；不要用杀掉其他会话或删除检查点强行抢占。若接管时报告仍有未决事务，先确认旧进程已停、原写事务已结束，再启动并核对[持仓、未决和待投影回报](event-lifecycle.md#故障分界)。

## 迁移

在 `backend/` 运行[仓库迁移器](../cmd/migrate/main.go)。它使用指定的 `DATABASE_URL`，默认运行二进制内嵌的 [SQL](../db/migrations)，不依赖旁置目录。外部 `-path` 只用于明确选择另一组迁移。网关启动是否自动迁移由启动配置控制。不要在迁移进行时并行启动网关。

```bash
make migrate
```

核对 `schema_migrations` 的版本和 dirty 标记。对可丢弃的本地库可验证 `make migrate-down` 只退一步，然后 `make migrate` 恢复。回退不保证数据可逆；检查每个 down 文件，版本脏、外键冲突或违反数值约束时停下检查，不能直接重置版本号。迁移工具及前置规则见 [golang-migrate](https://github.com/golang-migrate/migrate) 和[迁移政策](../CONTRIBUTING.md#数据库与生成物)。

对需保留的远程环境，先按[整体恢复流程](../../docs/operations.md#升级与恢复)确认授权、备份、主库及复制健康。旧手册使用复制延迟小于 1 秒作为演练前提，仓库不能证明该拓扑或阈值适用于具体环境，须现场核实。迁移前确认能观察连接池与迁移结果告警；仓库未供应完整告警规则，独立 CLI 也不初始化遥测，要以退出状态、日志和数据库版本为准。对同一失败不能连续执行下迁：获准且适用时只退一步，修复后重新验证再上迁。若部分迁移已改写需保留的数据，按恢复点从备份恢复并核对外部交易。大表重写后在低峰安排 `VACUUM (ANALYZE)`，检查死元组、统计信息和索引膨胀；阈值须按目标库核实。主库切换时先核对新主的迁移状态、唯一写入者及未决交易，按授权补齐缺失迁移再切换应用 DSN。确认连接实际进入新主，核对[连接池指标](../internal/infra/persistence/postgres/pool_metrics.go)，不要盲目重复迁移。

## 本地指标链路

先确认 Docker Compose、端口与本机数据范围。进入 [deployments/telemetry](../deployments/telemetry)，在进程环境提供专用的非空 `MELTICA_GRAFANA_PASSWORD`；已存在的数据卷会保留初始化时的登录状态。采集器、Prometheus 和 Grafana 只发布到回环地址。

```bash
docker compose config -q
docker compose up -d
curl --retry 10 --retry-connrefused --retry-delay 1 -fsS http://127.0.0.1:13133/
curl --retry 10 --retry-connrefused --retry-delay 1 -fsS http://127.0.0.1:9090/-/ready
curl --retry 10 --retry-connrefused --retry-delay 1 -fsS http://127.0.0.1:3001/api/health
```

为需要监控的本地网关复制开发配置，在同一目录使用私有的 `app.local.yaml`，开启指标，指定 OTLP HTTP 基址 `http://127.0.0.1:4318`，允许该本地明文传输。不要在基址重复写 `/v1/metrics`。设置 `OTEL_ENABLED=false` 或 `OTEL_METRICS_ENABLED=false` 会禁用采集；无 YAML 地址时检查 [SDK 环境设置](https://opentelemetry.io/docs/specs/otel/protocol/exporter/)，避免把数据发送到未知目标。

使用开发文件时通过 `make run CONFIG_FILE=config/app.local.yaml` 选择它；不要同时设置禁用环境变量。若从根手册的临时库开始，在终端一的子 Shell 中修改 **scratch 副本**的指标设置，用下面一行替换原来带 `OTEL_ENABLED=false` 的启动行，仍使用同一个临时库和独立注册表：

```bash
(cd backend && OTEL_ENABLED=true OTEL_METRICS_ENABLED=true make run CONFIG_FILE="../$scratch/backend/config/app.yaml")
```

等至少一轮导出与抓取，再依次检查[采集器输出](http://127.0.0.1:8889/metrics)、[抓取目标](http://127.0.0.1:9090/targets)和 [Grafana](http://127.0.0.1:3001) 的 Meltica 目录。网关只导出指标。采集器只对外提供抓取端点，不要求 Prometheus 接收 remote write。看板由[文件](../deployments/telemetry/grafana-dashboards.yml)供应，持久变更应修改[源 JSON](dashboards)。停止本机栈用 `docker compose down`，保留数据卷。

池的 `available`、`capacity` 指普通可借槽位和普通上限。使用率按 `1 − available / capacity` 计算。活跃租约还包含已进入订阅的公开成交和临时执行回报，可以大于容量，不能直接除以容量。观察[积压与扇出](event-lifecycle.md#路由与所有权)时同时查 `eventbus.delivery.blocked`，区分单订阅满时驱逐与整次扇出失败。

### 远程采集前提

本地栈没有验证远程安全和高可用。接入远程前校验 OTLP TLS、接收方认证、Prometheus 身份验证、采集器至 Prometheus 链路的双向 TLS 和受限网络访问。关闭 `otlpInsecure`，按[导出器](../internal/infra/telemetry/telemetry.go)要求使用一致的 HTTPS 配置。验证网关拒绝不受信任的证书，抓取端不带客户端证书时失败、带获授权证书时成功。余额和交易活动属于受限指标。按实际负载确定批量与内存上限、留存与压缩，验证采集器故障切换和长时存储恢复；需要复制时另验远端写入或联邦方案，不向未核实的接收端发送。

## 故障定位

| 现象 | 核对和恢复判断 |
| --- | --- |
| 启动失败或连接不上 | 核对监听冲突、调用工作目录、显式数据库、迁移、清单及固定版本；非开发环境检查令牌。用模块列表与风险快照分别验证 HTTP 和运行状态 |
| 同步失败或无法登记 | 核对运行环境中的 Git、专用配置、引用、上次成功提交、名称归属与当前契约，按[来源校验](../../docs/strategy-marketplace.md#本机制作与验证)检查同一提交。登记失去回执时先比对网关清单和实际哈希 |
| 有连接但没有成交或回报 | 分别核对已配置订阅、套接字、私有订阅确认和标的状态。安静市场不等于断线；不能用成功 Ping 推断存在报价。检查订阅丢弃和队列，按[事件交接](event-lifecycle.md#故障分界)分辨故障阶段 |
| 看板无样本 | 核对服务启动顺序、基址、环境过滤、连接别名和时间范围。无私有会话不应显示旧余额。金额按资产单位，余额面板要求同轮采集；采集超过 90 秒显示未知。拒绝比例是回报而非订单比例；首次采样前的变化不能由速率还原 |
| 请求或连接池积压 | 比较已获取连接与总量、对象池借用时长、订阅驱逐、发布失败阶段和 outbox 中待处理、处理中及隔离记录。不要以重建整个库代替核对未决单，也不要对账户动作无条件重试 |
| 上下文恢复未核实 | 界面保留的定义不代表数据库内容。检查唯一写入者和原事务结果；按[上下文核对步骤](../../docs/control-plane.md#回执和配置不一致)检查主库、运行意图和订单锁，不能重发导入探测结果 |
| 停止未确认、锁存或连接中断 | 先查存储和账户交接是否恢复，再重试停止或核对原订单。启动时发现异常中断须显式审阅恢复。见[订单准入](../../docs/order-safety.md#停单与恢复) |

通过 `go run` 或 `make run` 终端中断时，外层命令也会收到信号。确认网关日志出现 `shutdown completed`、监听已释放且下次启动的风控状态符合预期；不要只凭终端退出码判断是否正常交接。
