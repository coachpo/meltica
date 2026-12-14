# Meltica 操作台

在浏览器中检查行情和策略、跟踪运行实例、核对订单和管理控制操作。通过[网关 REST API](frontend-api.yaml)读写；运行状态是带检查时间的快照。语言、明暗和配色可在导航区切换，访问令牌只保留在当前页面内存。

## 构建与运行

在 `frontend/` 使用 Node.js 24 和 [package.json](package.json) 指定的 pnpm。先启动[网关](../backend/README.md#启动网关)。若出现 `ERR_PNPM_IGNORED_BUILDS`，即使依赖目录存在，也应先明确所列构建脚本是否获准执行。

```bash
pnpm install --frozen-lockfile
NEXT_PUBLIC_API_URL=http://127.0.0.1:8880 pnpm dev
```

打开[操作台](http://127.0.0.1:3000)。开发模式用于编辑与排查；验收前停止开发服务，使用生产构建：

```bash
NEXT_PUBLIC_API_URL=http://127.0.0.1:8880 pnpm build
HOSTNAME=127.0.0.1 PORT=3000 pnpm start
```

`NEXT_PUBLIC_API_URL` 在构建时生效。不要把令牌写进公开变量、镜像或 URL。见[部署与回退](docs/operations.md)。

也可在相同目录构建本地镜像；先释放 3000 端口。

```bash
docker buildx build --load --build-arg NEXT_PUBLIC_API_URL=http://127.0.0.1:8880 -t meltica-console:local .
docker run --rm -p 127.0.0.1:3000:3000 meltica-console:local
```

## 操作入口

新网关的策略库为空。可用[Git 来源](http://127.0.0.1:3000/library/sources)核对提交并分批登记，或上传本地脚本。同步不等于登记，登记不等于刷新运行时；两种入口共用同一个[注册表](../docs/strategy-runtime.md)。

出现过期数据或多标签冲突时，重新读回当前对象再确认。页面刷新后需重新设置令牌；有交易结果未知时，先查原请求而不是再提交。可从[行情](http://127.0.0.1:3000/markets)开始，也可进入[策略库](http://127.0.0.1:3000/library)、[连接](http://127.0.0.1:3000/connections)、[实例](http://127.0.0.1:3000/instances)或[风控](http://127.0.0.1:3000/risk)。

[架构和主题](ARCHITECTURE.md) · [开发与验证](CONTRIBUTING.md) · [跨单元验收](../docs/control-plane-e2e.md) · [系统入口](../README.md)
