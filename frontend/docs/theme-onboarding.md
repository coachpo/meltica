# Theme palettes

> **读取时机**：新增或修改调色板、默认主题或首屏主题初始化前。
> **适用路径**：`frontend/src/components/ui/theme-config.ts`、`frontend/src/components/ui/theme-provider.tsx`、`frontend/src/components/ui/theme-script.tsx`、`frontend/src/components/theme-toggle.tsx`、`frontend/src/app/globals.css`

Register the palette, its attribution and any new default in the [theme catalog](../src/components/ui/theme-config.ts). Supply matching light and dark OKLCH tokens in [global styles](../src/app/globals.css) and update the [switcher swatches](../src/components/theme-toggle.tsx). Check both themes, chart and sidebar colors, and the width of the preview description.

The [pre-hydration script](../src/components/ui/theme-script.tsx) and [provider](../src/components/ui/theme-provider.tsx) must agree on valid IDs and fallback behavior. Verify the selected palette survives reload without flashing the default. Run `pnpm test src/components/ui/theme-provider.test.tsx` in `frontend/` for [dataset and storage coverage](../src/components/ui/theme-provider.test.tsx).
