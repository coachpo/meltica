# 网关架构

## 进程职责

[网关入口](cmd/gateway)先确认配置与监听地址，建立数据库和迁移条件，获得独占风控写入权，确认前序上下文事务已结束，恢复账户敞口和动态定义，再把服务交给控制台。装配错误必须中止启动。关闭时先停止新的控制请求，等待运行工作和账户回报交接，再关闭事件总线、对象池、风控记录、遥测与数据库。[迁移 CLI](cmd/migrate)只负责模式迁移。

## 分层

- [domain](internal/domain)：无 I/O 的事件、订单、标的、交易规则、仿真与存储接口。事件标签和精度同时约束适配器、持久化重投与脚本。
- [app](internal/app)：组织流程与运行生命周期。连接管理器选择适配器并维护注册、连接与订阅状态；分发器按路由将标准事件交给总线。策略运行时负责定义、版本和启停，脚本加载与执行由 [js](internal/app/lambda/js) 隔离，通用交易操作在 [core](internal/app/lambda/core)，[strategies](internal/app/lambda/strategies) 定义元数据和校验规则。
- [infra](internal/infra)：对接交易所、HTTP、配置、PostgreSQL、对象池、事件总线和指标；具体 SQL 及数值转换不进入领域接口。网关测试用的封闭传输和本机数据库来自 [testutil](internal/testutil)。

[校验入口](cmd/gateway/validate.go)只读一个来源目录，不进入网关启动流程。[策略来源](internal/app/catalog)协调用户显式操作；[Git 读取器](internal/infra/gitmarket)只交付一个经过校验的提交，PostgreSQL 保存可替换快照。网关加载器是正式注册表的唯一写入方；[名称和登记决策](../docs/adr/0005-strategy-sources.md)独立于运行目录与实例归属。

## 状态归属

| 需要回答的问题 | 权威状态 | 重启与失败 |
| --- | --- | --- |
| 某连接或实例是否正在工作 | 运行管理器及实际订阅 | 数据库定义和上次运行意图不是在线证明。动态连接不自动重连；启动前重新协调依赖 |
| 策略绑定了什么 | 清单、已加载目录及实例各自的固定哈希 | 目录编译失败保留旧目录；单个运行实例切换失败需核查各实例结果 |
| 成交是否入账 | 锁定的订单与成交记录 | 通知可重复或丢失。账本投影先于扇出，重放不能重复增加成交；结果未核实维持占用 |
| 能否再扣款 | 账户身份、交易所当前可用额、本地订单和资金动作占用 | 划转与派单共用账户级串行检查；不能拿缓存余额代替当前私有读取 |
| 行情是否完整 | 本机观测、范围覆盖和顺序断点 | 采集任务在进程中；历史和续传进度在库中。历史修补不为正在运行的模拟盘提供事后流动性 |
| 模拟结果能否复核 | 固定输入、模型版本、仿真账本和已保存报告 | 运行快照不是持久化完成证明。进程退出后先检查报告再决定是否重跑 |

控制写入由 [HTTP 控制层](internal/infra/server/http)核对版本后串行处理。[连接、路由、实例和整份恢复](internal/infra/persistence/postgres/store.go)使用同一写入边界：启动时独占检查，写入时在共享事务锁内核对原进程的写入权；单项提交未核实时保留无关运行会话，不以旧快照补偿。整份恢复结果未核实时则停止动态资源，不恢复旧实例。两种情况都按[已知状态](../docs/control-plane.md#回执和配置不一致)处理。紧急停单不排在配置写锁之后；归档及模拟任务不持有这个锁。记账和派单之间的次序见[事件交接](docs/event-lifecycle.md)。历史回放和实时模拟由 [lab](internal/app/lab) 向同一[仿真引擎](internal/domain/simulation)提供不同的时间和输入，不能注册实盘执行器。

[行情范围页](internal/infra/persistence/postgres/market.go)将 PostgreSQL 结果逐行读入领域观测，缺口、行与翻页游标来自同一个数据库快照；不为回测大页同时保留整页数据库结构和整页领域结构。其他归档写入、目录、缺口与连续性查询走 [sqlc](internal/infra/persistence/postgres/sql/market.sql)。[测量和逐字段核对](../docs/market-lab-e2e.md#范围读取与回放复核)覆盖三种真实数据粒度。

## 专题

[连接缓存与历史查询的边界](docs/adr/0002-provider-cache-boundary.md) · [交易所适配器组合验收](docs/adapter-e2e.md)

[网关术语](docs/glossary.md) · [事件交接与重投](docs/event-lifecycle.md) · [交易所接入](docs/exchange-onboarding.md) · [运维与遥测](docs/operations.md) · [网关验收](docs/gateway-e2e.md) · [系统契约](../ARCHITECTURE.md#契约与专题)
