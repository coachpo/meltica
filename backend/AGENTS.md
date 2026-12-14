# 网关

- 从 `backend/` 运行 Go 1.25 工具链。持久化测试自行启动数据库，已有 PostgreSQL 不能代替 Docker。先测试所改包，再跑 `make lint && make test` 与 `make coverage`。具体前提和构建见[验证](CONTRIBUTING.md#验证)。
- SQL 或表结构变化后运行 `make sqlc` 并审查差异，不手改 `internal/infra/persistence/postgres/sqlc/*.go`。变更配置同步安全示例与 CI 输入。
- 单元测试与实现同包或相邻，跨包场景用 `tests/contract/`，不要用运行中的网关数据库替代隔离测试库。
