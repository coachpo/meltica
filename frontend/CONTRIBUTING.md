# 操作台贡献约定

[全仓约定](../CONTRIBUTING.md)之外，在 `frontend/` 遵守以下边界。

## 页面与组件

- TypeScript 严格模式，两个空格、单引号、文件名 kebab-case，组件导出 PascalCase。路由和布局默认服务端渲染；需要状态、浏览器 API 或交互时把客户端边界放在真正需要它的组件上。
- 路由独有逻辑就近放置，共用交互和基础控件放在 [components](src/components)。优先复用既有 shadcn/Radix 原语和原生 Web 语义，使用语义令牌、变体及 `cn` 组合。`cn` 只拼接类名，互斥的外观由变体选择，不依赖传参顺序消解冲突。不要复制另一套主题、弹窗或兼容属性。编辑器须保留可读、可编辑的纯文本路径。
- [lib](src/lib) 放可复用的数据逻辑而非页面渲染。按领域直接导入请求与查询模块；统一转出全部模块会让概览也加载登记、划转和仿真写入代码。网关请求经过 [API 边界](src/lib/api)的 JSON/文本或流式读取、Zod 和统一错误处理。只有 API 边界可直接调用 `fetch`。保留策略校验诊断，不把它当作传输错误。新增路径按[跨单元约定](../CONTRIBUTING.md#meltica-单元)同步，测试替身只模拟实际支持的状态和错误。
- 查询键在 [query-keys.ts](src/lib/hooks/query-keys.ts) 维护，过滤条件可序列化，等价筛选共用稳定的键。写操作要明确结果、错误和受影响缓存，含关联对象、历史、余额和失活查询。验证重试与失效行为，不把模糊写结果当成重试许可。

共享上下文的客户端装配放在 [providers](src/components/providers)，连接编辑表单则属于连接路由。改查询默认值要在[统一入口](src/lib/react-query.ts)核对重试、新鲜度和首屏状态，并补水合与失效测试。适配器能力发现和连接编辑保持分工，元数据变化要核对 TC_011–012；备份恢复必须通过同一份脱敏校验。风险字段在表单就地验证，只提交契约支持的配置；成功和失败都要有明确反馈。

对需要审阅的操作，使用[审阅范围](src/lib/hooks/use-review-scope.ts)绑定当前页面和授权。跨越异步核对后检查范围，写请求把同一 `beforeSend` 交给 HTTP 客户端，不能把它放进请求正文，也不能让组件卸载中止已发请求。[确认对话框](src/components/confirm-dialog.tsx)的 `onSuccess` 负责当前页面跳转、清稿和下一步，不能在等待写入的回调中直接切换工作区。[任务启动](src/lib/hooks/use-task-receipts.ts)的成功结果由原审阅在 `onSuccess` 中接管，或在 `onLateSuccess` 中交给本标签页待查列表；不能提前清掉查找字段。用[迟到读取与回执](tests/TC_036_retired_reviews.test.ts)核对两种相反的时序。见[控制契约](../docs/control-plane.md#审阅的有效范围)。

## 验证

```bash
pnpm check:api-types
pnpm typecheck
pnpm lint
pnpm test
```

契约变更先 `pnpm generate:api-types`，再检查差异。单元和组件测试用 `*.test.ts(x)` 就近放置或置于 `__tests__/`。用 [MSW](src/mocks) 验证客户端与响应边界，新增 API 助手须补覆盖。Vitest 的替身不隔离浏览器；运行时契约和可见流程交给[生产预览的 Playwright 验收](../docs/control-plane-e2e.md)。页面改动按[界面验收](docs/ui-acceptance-criteria.md)检查。
