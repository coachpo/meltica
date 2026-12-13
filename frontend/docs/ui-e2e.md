# 控制端验收

> **读取时机**：选择浏览器回归场景或生成交互测试前。
> **适用路径**：`frontend/tests/**`、`frontend/src/app/**/page.tsx`、`frontend/src/components/code/**`

## 执行边界

在 `frontend/` 使用已安装浏览器的 Playwright。先按[本地启动](../README.md#local-start)连接独立测试网关，确认页面可访问，再运行 `PLAYWRIGHT_BASE_URL=http://localhost:3000 pnpm test:e2e`。按场景传入对应的[测试文件](../tests)。[编辑器用例](../tests/strategy-module-editor.spec.tsx)固定访问 `localhost:3000`，更改环境变量不会重定向它。浏览器测试可提交表单；网关和数据库必须可丢弃。

## 场景与状态

变更对应流程时选择下表场景；共享路由、查询层或浏览器环境变化时扩大范围。单个默认浏览器运行不代表已完成跨浏览器验收。

| 触发范围 | 验收点 | 当前记录 |
| --- | --- | --- |
| 实例表单 TC_001–003 | 切换 JSON 与引导表单、必填 ID、取消。 | 未验证：缺隔离 UI 会话。 |
| 提供方 TC_004–005 | 名称必填、取消不提交。 | 未验证：缺隔离 UI 会话。 |
| 模块 TC_006–010 与 [编辑器用例](../tests/strategy-module-editor.spec.tsx) | 源码查看和关闭、剪贴板失败、空提交、模板和取消；检查诊断清除。 | 未验证：需 grid 制品、[TC_006](../tests/TC_006_strategy_modules_copy_failure.test.ts) 的浏览器缺少 Clipboard API（不只是写入被拒）及编辑器页面。 |
| 适配器 TC_011–012 | 从网关取得两种适配器的字段和默认值。 | 未验证：需测试网关元数据。 |
| 风控 TC_013–014 | 空限额保存失败及取消恢复原值。 | 未验证：需具备[TC_014 断言的初始限额](../tests/TC_014_risk_cancel_edit.test.ts)的隔离网关。 |
| 布局与交互 | 在 Chrome、Edge、Safari、Firefox 的桌面、平板和移动尺寸下核对位置、间距和对齐偏差 ≤ 2px；检查字体与颜色、悬停/激活/禁用状态、文字与图标遮挡、控件响应和过渡。 | 未验证：需相应设计基准及浏览器矩阵。 |

## 按路径生成用例

仅在指定自动探索时使用此流程。它依赖 Playwright MCP、Memory MCP、MCP-Shrimp Task Manager 和 Sequential Thinking；这些工具未随客户端声明，先确认执行环境提供。

1. 从入口页出发，不预设业务知识。用 Playwright MCP 识别可达操作，用 Memory MCP 按 URL、页面结构和上下文标记状态；同一 URL 下的弹窗和表单状态不得合并。
2. 将操作及到达它的完整路径压入 MCP-Shrimp 任务栈。按后进先出进行深度优先遍历：重放路径、执行操作，待页面稳定后判重。新状态继续入栈，遇到已访问状态或叶子就生成用例，用 Sequential Thinking 确定回溯点并重放，直至栈空。
3. 每条路径独立成例，记录标题、前提和操作顺序，以 URL、标题、关键元素或反馈变化为断言。遵守[浏览器测试命名](../CONTRIBUTING.md#verification)，同时交付测试报告。
