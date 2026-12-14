# 网关贡献约定

[全仓贡献流程](../CONTRIBUTING.md)适用于本单元。以下命令从 `backend/` 运行。

## 包与状态

- 先按[网关分层](ARCHITECTURE.md#分层)确定修改入口。命令只装配运行所需组件，依赖通过构造函数传入；避免可变全局状态。包名简短；对所改 Go 文件运行 `goimports` 和 `gofmt`。
- 修改事件、订单、路由、标的和控制消息时检查 JSON 与克隆语义；包含切片、映射或复用对象的载荷要验证接收方不能改写彼此的状态。新增池化类型要验证回收、重置、取消与关闭。
- 新缓存要说明权威来源、写入顺序、重启恢复或失效条件，记录命中与未命中指标，接入看板并核对失效行为。需要持久化的状态先提交再暴露。配置变化同时更新开发、[示例](config/app.example.yaml)及 [CI 配置](config/app.ci.yaml)，使用非敏感、确定的输入。
- 业务决策不能依赖指标是否可用。变更仪表名、标签、单位或连接生命周期时，在实际采集边界检查[看板查询](docs/dashboards)，同时用测试核对看板和告警使用的标签名，区分零值、无样本和已失效的旧序列。

### 下单与账户

保持限额计算确定且不产生外部写入。只有显式的预留、提交、确认或恢复操作可以改变相应状态。用十进制边界和受控时钟核对启动、HTTP 和运行时的判定及拒绝原因，验证放行和拦截后的下游调用，拒绝原因要能供脚本与控制台辨识。交易所协议放在适配器内，凭据解析不能随策略下沉。改路由须核对顺序、订阅增减、失败补偿和取消后的资源归属。参见[订单准入](../docs/order-safety.md)与[事件交接](docs/event-lifecycle.md)。

## 数据库与生成物

现有迁移链同时服务内嵌启动、命令行、sqlc 和往返测试。每次表结构变化用[下一个编号的一对 up/down SQL](db/migrations)，保留 [embed 入口](db/migrations/embed.go)。撤销脚本用于显式的模式回退和验证，不是为可丢弃数据维护双轨。检查下迁可能损失的数据，更新往返测试的目标版本。需要保留已发布数据库时，遵守[全仓迁移政策](../CONTRIBUTING.md#兼容与迁移)。

修改迁移或[查询](internal/infra/persistence/postgres/sql)后，用 [sqlc 配置](sqlc.yaml)指定的入口生成；审查新文件与差异，不改生成的 Go 文件。保留真实 PostgreSQL 的约束、数值精度和事务失败路径覆盖。

```bash
make sqlc
go test -race -count=1 ./cmd/migrate ./internal/infra/persistence/postgres ./tests/contract/persistence
```

## 验证

使用 Go 1.25、可运行竞态检查的工具链、Git 和本机 Docker。来源测试只用程序生成的本地临时 Git 仓库，保持与外网、服务账户配置和私有仓库隔离。生成文件、校验和真实执行的边界见[来源契约](../docs/strategy-marketplace.md)。[测试辅助代码](internal/testutil/testpostgres)为每个用例提供独立 PostgreSQL 16 数据库。包含多个数据库用例的包以 `testpostgres.Run` 作为 `TestMain` 入口，每次执行只启动一套临时服务，从一次完整内嵌迁移后的初始库[派生测试库](https://www.postgresql.org/docs/16/sql-createdatabase.html)，不要向模板连接、写入夹具或跨测试复用池。不使用该入口的独立测试在自己的容器中应用内嵌迁移。容器、SQL 就绪或迁移失败是测试失败。`*_test.go` 就近验证行为，跨包流程放在 [tests/contract](tests/contract)。共享夹具需清晰暴露数据库、网络替身和生命周期前提，不使用个人数据库或实际交易连接。

修改 SQL、迁移或存储实现时，提交 PR 前运行 `go test ./tests/contract/persistence -count=1 -race -v`，确认 `TestPostgresPersistenceStores` 实际执行；在可丢弃库验证双向迁移。

先运行变更包的针对性测试，再按影响运行：

```bash
git --version
go mod verify && go mod tidy -diff
make lint && make vet
make test && make coverage
make build
```

多个包会同时发起 PostgreSQL 启动，CPU 数不能代表 Docker 的启动能力。`make test` 和 `make coverage` 用 `TEST_PACKAGES` 控制[包级并发](https://pkg.go.dev/cmd/go@go1.25.14#hdr-Compile_packages_and_dependencies)，资源较少时可用 `make TEST_PACKAGES=2 coverage`。不限制用例内部并行，不关闭竞态检测或延长用例时限。

[Makefile](Makefile) 与 [CI](../.github/workflows/ci.yml) 是工具版本和门槛依据。TS-01 要求实际语句覆盖率至少 70%；按跨包有效执行并集合计，不按显示的舍入百分比判断。`go tool cover -html=coverage.out -o coverage.html` 可定位缺口。发行目标含 Linux ARM64 时另跑 `make build-linux-arm64`；它只产生二进制，配置和脚本需另行提供。
