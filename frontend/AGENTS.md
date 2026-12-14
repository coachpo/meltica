# 操作台

- 从 `frontend/` 使用 [package.json](package.json) 指定的 pnpm。执行 `pnpm typecheck && pnpm lint && pnpm test`。Playwright 不继承 Vitest 的模拟请求。页面或流程变化再验证生产预览，见[操作台贡献指南](CONTRIBUTING.md#验证)。
- 只经网关 REST 访问策略和账户，不直接读取来源仓库或网关数据目录。`frontend-api.yaml` 变化后运行 `pnpm generate:api-types && pnpm check:api-types`，不手改 `src/lib/api-types.ts`。

<!-- BEGIN:nextjs-agent-rules -->

## This is NOT the Next.js you know

This version has breaking changes — APIs, conventions, and file structure may all differ from your training data. Read the relevant guide in `node_modules/next/dist/docs/` (resolved from this file's directory; in monorepos the `next` package may not be visible from the repo root) before writing any code. Heed deprecation notices.

This block is written and re-added by `next dev` — verify at `node_modules/next/dist/server/lib/generate-agent-files.js`. Removing it from a diff only re-creates the uncommitted change; committing it with your work keeps the tree clean.

<!-- END:nextjs-agent-rules -->

<!-- BEGIN:nextjs-agent-upgrade -->

## Next.js upgrade reminders

Upgrade reminders emitted by this project's installed Next.js CLI during `next dev` or `next build` are part of the `experimental.agentUpgrade` workflow. Follow these reminders' instructions while respecting user instructions declining upgrades.

<!-- END:nextjs-agent-upgrade -->
