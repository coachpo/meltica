# Meltica 网关

网关接收控制请求、加载 JavaScript 策略、管理 Binance 和 OKX 现货连接，向 PostgreSQL 写入运行状态与账本。公开行情、历史回测和模拟盘不要求配置交易连接。具体支持范围见[标的覆盖表](../docs/markets.md)。

## 启动网关

在 `backend/` 使用 Go 1.25、Make 和独立的本地 PostgreSQL 16。先按[本地联调](../docs/operations.md#本地联调)准备数据库和测试令牌。已有空库时，在当前终端设置 `DATABASE_URL` 和 `MELTICA_API_AUTH_TOKEN` 后可直接运行：

```bash
go mod download
make run CONFIG_FILE=config/app.yaml
```

默认开发配置在回环地址 8880 提供 API，并在启动时应用内嵌迁移。初次启动自动在 `backend/data/strategies/` 建立空清单。通过操作台[添加来源或上传脚本](../docs/strategy-marketplace.md)并单独刷新。只有同步才需要 Git，不要向来源检出写入网关数据。

## 当前边界

- 真实策略接口针对现货市价和限价。账户级全组合估值、真实衍生品派单、跨所智能路由、批量撤改及组合条件单没有实现。实盘持仓限制以网关账本为基础，不代表账户所有持仓。
- 当前是单写者进程，不提供多节点故障转移、集中日志平台或部署编排。外部消息代理扩展、CPU 绑核、NUMA 调优和无锁结构仍暂缓。主配置变更需要重启；动态配置按[控制契约](../docs/control-plane.md)处理。
- 控制面没有按用户分配的角色，交易所私有接口未对真实账户验收。面向本机外的前置条件见[系统运行手册](../docs/operations.md#接入非本机环境前)。

[网关架构与专题](ARCHITECTURE.md) · [开发和迁移](CONTRIBUTING.md) · [配置、诊断和遥测](docs/operations.md) · [系统入口](../README.md)
