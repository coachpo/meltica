# 主题与显示偏好

> **读取时机**：更改配色、首屏主题、语言偏好或相关控件之前
>
> **适用路径**：`frontend/src/components/ui/theme-*.tsx`、`frontend/src/components/ui/theme-config.ts`、`frontend/src/components/theme-toggle.tsx`、`frontend/src/app/globals.css`

## 令牌与配色

[配色目录](../src/components/ui/theme-config.ts)使用稳定 ID。Lunar bronze 的暖色用于导航和操作，红、绿、警告色保留给状态及数据；交易判断还要有文字或图标。外来配色保留原始出处。[shadcn 主题入口](https://ui.shadcn.com/themes)现在指向项目创建器；变量约定参考[主题文档](https://ui.shadcn.com/docs/theming)，现有配色以仓库令牌为准。用真实表格、表单、状态与图表核对可读性。

增加配色时同步[语义令牌](../src/app/styles/tokens.css)、双语名称和说明，核对[选择器](../src/components/theme-toggle.tsx)的色样，分别检查浅色与深色下的侧栏、图表与预览说明宽度。页面不要引入局部硬编码色板。新增强调色不能让普通动作看起来像拒单或警报。

## 首屏与切换

- 初始绘制前的[主题脚本](../src/components/ui/theme-script.tsx)与[运行时偏好](../src/components/ui/theme-provider.tsx)共享有效 ID 和默认值。测试系统、浅色、深色、无效存储值、禁止写入以及刷新后的首屏，避免先渲染一种主题再跳变。
- [语言](../src/components/providers/locale-provider.tsx)独立于配色。检查初始请求、切换、刷新和禁止保存时的提示；表单内容和已审阅对象不能随语言重置。UI 数字和日期本地化不改变原始精度、ID 或 UTC 边界。

在 `frontend/` 执行 `pnpm test src/components/ui/theme-provider.test.tsx src/lib/locale.test.ts`，再按[界面验收](ui-acceptance-criteria.md)核对生产预览。
