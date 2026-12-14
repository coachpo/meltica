import { test, expect, BASE_URL } from './test-helpers';
import type { Page } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';

test.use({
  viewport: { width: 390, height: 844 },
  hasTouch: true,
  locale: 'en-US',
  contextOptions: { reducedMotion: 'reduce' },
});
async function visit(page: Page, name: string) {
  await page.getByRole('button', { name: '打开导航' }).tap();
  const nav = page.getByRole('dialog', { name: '工作区' });
  await nav.getByRole('link', { name, exact: true }).tap();
  await expect(nav).toBeHidden();
}

async function verify(page: Page) {
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth - innerWidth),
  ).toBeLessThanOrEqual(0);
  const results = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'])
    .analyze();
  expect(results.violations.map((v) => [v.id, v.nodes.map((n) => n.target)])).toEqual([]);
}

async function start(page: Page, token: string) {
  await page.goto(BASE_URL);
  await page.getByRole('button', { name: '简体中文' }).tap();
  await expect(page.getByRole('heading', { name: '运行概览' })).toBeVisible();
  await page.reload();
  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
  await page.getByRole('button', { name: '访问授权 · 未设置令牌' }).tap();
  await page.getByLabel('网关令牌', { exact: true }).fill(token);
  await page.getByRole('button', { name: '设置令牌', exact: true }).tap();
  await expect(page.getByRole('button', { name: '访问授权 · 已设置令牌' })).toBeVisible();
}

test('TC_024 - keyboard focus, touch navigation, persisted theme and Chinese transfer confirmation', async ({
  page,
  gateway,
}) => {
  await page.goto(BASE_URL);
  await page.keyboard.press('Tab');
  const skip = page.getByRole('link', { name: 'Skip to content' });
  await expect(skip).toBeFocused();
  await skip.press('Enter');
  await expect(page.getByRole('main')).toBeFocused();
  const appearance = page.getByRole('button', { name: 'Appearance' });
  await expect(appearance).toBeEnabled();
  await appearance.focus();
  await expect(appearance).toBeFocused();
  await page.keyboard.press('Enter');
  const theme = page.getByRole('dialog', { name: 'Appearance' });
  await theme.getByText('Dark', { exact: true }).tap();
  await theme.getByRole('searchbox', { name: 'Find palette' }).fill('VS Code');
  await theme.getByText('VS Code', { exact: true }).tap();
  await page.keyboard.press('Escape');
  await expect(appearance).toBeFocused();
  await start(page, gateway.token);
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await expect(page.locator('html')).toHaveAttribute('data-theme-palette', 'vs-code');
  await visit(page, '资金划转');
  await page.getByRole('combobox', { name: '连接', exact: true }).selectOption('fixture-account');
  await page.getByRole('button', { name: '检查账户' }).tap();
  await page.getByRole('combobox', { name: '转出账户' }).selectOption('funding');
  await page.getByRole('combobox', { name: '转入账户' }).selectOption('trading');
  await page.getByRole('textbox', { name: '币种代码' }).fill('USDT');
  await page.getByRole('textbox', { name: '金额', exact: true }).fill('0.700000000000000001');
  await page.getByRole('button', { name: '核对余额并复核' }).tap();
  const review = page.getByRole('dialog', { name: '复核内部划转' });
  await expect(review.getByText('资金账户 → 交易账户')).toBeVisible();
  await expect(review.getByText('wallet-user')).toBeVisible();
  await verify(page);
  await review.getByRole('checkbox').check();
  await review.getByRole('button', { name: '确认划转' }).tap();
  const confirmed = page.getByRole('dialog', { name: '划转结果' });
  await confirmed.getByRole('button', { name: '向交易所核对' }).tap();
  await expect(confirmed.getByText('成功', { exact: true })).toBeVisible();
  await confirmed.getByRole('button', { name: '关闭对话框' }).tap();
  await verify(page);
  await page.getByRole('button', { name: 'English' }).tap();
  await expect(page.getByRole('heading', { name: 'Transfer journal' })).toBeVisible();
  await page.reload();
  await expect(page.locator('html')).toHaveAttribute('lang', 'en');
  await expect(page.getByRole('button', { name: 'Access · no token' })).toBeVisible();
  await expect(page.getByText(/0.700000000000000001/)).toHaveCount(0);
});

test('TC_024 - Chinese archive, backtest and paper controls on a touch screen', async ({
  page,
  gateway,
}) => {
  await start(page, gateway.token);
  await visit(page, '行情与归档');
  await page.getByRole('button', { name: '查看 okx:SPOT:X-Y' }).tap();
  await page.getByRole('dialog', { name: 'X-Y' }).getByRole('link', { name: '1 分钟 K 线' }).tap();
  const startBound = page.getByRole('group', { name: '开始时间（含）' });
  const end = page.getByRole('group', { name: '结束时间（不含）' });
  await startBound.getByLabel('日期').fill('2026-01-02');
  await startBound.getByLabel('时间').fill('00:00');
  await end.getByLabel('日期').fill('2026-01-02');
  await end.getByLabel('时间').fill('00:30');
  await page.getByRole('button', { name: '拉取缺失行情' }).tap();
  await page.getByRole('button', { name: '开始下载' }).tap();
  await expect(page.getByText('已保存：30')).toBeVisible({ timeout: 10000 });
  await page.getByRole('button', { name: '查询本地行情' }).tap();
  await expect(page.getByText('归档未报告此时段存在缺口。')).toBeVisible();
  await page.getByRole('link', { name: '回测该时段' }).tap();
  const strategy = page.getByRole('combobox', { name: '固定策略版本' });
  const rev = strategy.getByRole('option', { name: /samples .*最新/ });
  await expect(rev).toHaveCount(1);
  await strategy.selectOption((await rev.getAttribute('value'))!);
  await page.getByRole('textbox', { name: '回看窗口' }).fill('2');
  await page.getByRole('textbox', { name: '下单数量' }).fill('0.1');
  await page.getByRole('button', { name: '复核仿真设置' }).tap();
  await page.getByRole('button', { name: '运行回测' }).tap();
  const chart = page.getByRole('slider', { name: '查看事件' });
  await expect(chart).toBeEnabled({ timeout: 10000 });
  await page.getByRole('button', { name: '下一笔成交' }).tap();
  await expect(page.getByText('fill-00000001')).toBeVisible();
  await page.getByRole('button', { name: '放大', exact: true }).tap();
  await verify(page);
  await visit(page, '行情与归档');
  await page.getByRole('button', { name: '查看 okx:SPOT:X-Y' }).tap();
  await page
    .getByRole('dialog', { name: 'X-Y' })
    .getByRole('link', { name: '模拟盘', exact: true })
    .tap();
  const log = strategy.getByRole('option', { name: /observer .*最新/ });
  await expect(log).toHaveCount(1);
  await strategy.selectOption((await log.getAttribute('value'))!);
  await page.getByRole('button', { name: '复核仿真设置' }).tap();
  await page.getByRole('button', { name: '启动模拟盘' }).tap();
  await page.getByText('模拟下单 · okx:SPOT:X-Y', { exact: true }).tap();
  const submit = page.getByRole('button', { name: '提交模拟订单' });
  await expect(submit).toBeEnabled({ timeout: 12000 });
  await page.getByRole('combobox', { name: '订单类型' }).selectOption('MARKET');
  await page.getByRole('textbox', { name: '数量 · X' }).fill('0.1');
  await submit.tap();
  await expect(page.getByText('全部成交', { exact: true })).toBeVisible({ timeout: 10000 });
  await page.getByRole('button', { name: '结束模拟盘' }).tap();
  await page
    .getByRole('dialog', { name: '结束模拟盘' })
    .getByRole('button', { name: '结束模拟盘' })
    .tap();
  await expect(submit).toHaveCount(0, { timeout: 10000 });
});

test('TC_024 - navigation and essential controls reflow at double text size', async ({ page }) => {
  await page.goto(BASE_URL);
  await page.addStyleTag({ content: 'html {font-size:200%}' });
  await expect(page.getByRole('link', { name: /Order gate/ })).toBeVisible();
  for (const [width, height] of [
    [768, 1024],
    [390, 844],
    [320, 256],
  ]) {
    await page.setViewportSize({ width, height });
    await verify(page);
    for (const name of ['简体中文', 'Appearance', 'Access · no token', 'Open navigation']) {
      const button = page.getByRole('button', { name });
      await expect(button).toBeInViewport({ ratio: 1 });
      const bounds = await button.boundingBox();
      expect(bounds?.width).toBeGreaterThanOrEqual(44);
      expect(bounds?.height).toBeGreaterThanOrEqual(44);
    }
    await page.getByRole('button', { name: 'Open navigation' }).tap();
    const menu = page.getByRole('dialog', { name: 'Workspaces' });
    await expect(menu.getByRole('link', { name: 'Risk limits' })).toBeVisible();
    expect(await menu.evaluate((e) => e.scrollWidth - e.clientWidth)).toBe(0);
    await page.keyboard.press('Escape');
    await expect(menu).toBeHidden();
  }
  await page.getByRole('button', { name: '简体中文' }).tap();
  await visit(page, '风险控制');
  await expect(page.getByRole('heading', { name: '风险控制' }).first()).toBeVisible();
  await verify(page);
});

test('TC_024 - show the complete selected pin at large text sizes, including after a locale switch', async ({
  page,
}) => {
  await page.setViewportSize({ width: 320, height: 780 });
  await page.goto(BASE_URL + '/lab?mode=backtest&key=okx:SPOT:X-Y&feed=1m');
  await page.addStyleTag({ content: 'html {font-size:200%}' });
  const field = page.getByRole('combobox', { name: 'Pinned strategy revision' });
  const selected = field.getByRole('option', { name: /samples .*Latest/ });
  await expect(selected).toHaveCount(1);
  const pin = (await selected.getAttribute('value'))!;
  const caption = (await selected.innerText()).trim();
  await field.selectOption(pin);
  await expect(field).toHaveValue(pin);
  await expect(page.getByText(caption, { exact: true }).filter({ visible: true })).toBeVisible();
  await verify(page);
  await page.getByRole('button', { name: '简体中文' }).tap();
  const localized = page.getByRole('combobox', { name: '固定策略版本' });
  await expect(localized).toHaveValue(pin);
  const translated = (
    await localized.getByRole('option', { name: /samples .*最新/ }).innerText()
  ).trim();
  await expect(page.getByText(translated, { exact: true }).filter({ visible: true })).toBeVisible();
  await verify(page);
});

test('TC_024 - notification controls remain usable while reading and restore keyboard focus', async ({
  page,
  gateway,
}) => {
  await page.clock.install();
  await page.goto(BASE_URL);
  const access = page.getByRole('button', { name: /Access ·/ });
  await expect(access).toBeEnabled();
  await access.press('Enter');
  await page.getByLabel('Gateway token', { exact: true }).fill(gateway.token);
  await page.getByRole('button', { name: 'Set token', exact: true }).press('Enter');
  const close = page.getByRole('button', { name: 'Close notification' });
  await expect(close).toBeVisible();
  await expect(access).toBeFocused();
  await page.keyboard.press('Alt+t');
  await expect(close).toBeFocused();
  const bounds = await close.boundingBox();
  expect(bounds?.width).toBeGreaterThanOrEqual(44);
  expect(bounds?.height).toBeGreaterThanOrEqual(44);
  await page.clock.fastForward(8000);
  await expect(close).toBeFocused();
  await close.press('Enter');
  await expect(close).toBeHidden();
  await expect(access).toBeFocused();
  await access.press('Enter');
  await page.getByRole('button', { name: 'Clear token', exact: true }).click();
  // The live-region fallback can carry the same words as the visible
  // notification. Check the operator-facing region, then both on dismissal.
  const notification = page.getByRole('region', { name: 'Notifications' });
  await expect(notification.getByText('Token cleared', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Appearance' }).tap();
  const dialog = page.getByRole('dialog', { name: 'Appearance' });
  await expect(dialog).toBeVisible();
  await expect(notification).toBeHidden();
  await expect(page.getByText('Token cleared', { exact: true })).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await page.clock.fastForward(8000);
  await expect(close).toBeHidden();
});

test('TC_024 - active receipts and an invalid document switch language without losing the draft', async ({
  page,
  gateway,
}) => {
  await page.clock.install();
  await page.goto(BASE_URL + '/recovery');
  await page.getByRole('button', { name: /Access ·/ }).tap();
  await page.getByLabel('Gateway token', { exact: true }).fill(gateway.token);
  await page.getByRole('button', { name: 'Set token', exact: true }).tap();
  const notice = page.getByRole('region', { name: 'Notifications' });
  const translated = page.getByRole('region', { name: '通知' });
  await expect(notice).toContainText('Token set for this tab');
  await page.getByRole('button', { name: '简体中文' }).tap();
  await expect(translated).toContainText('已为当前标签页设置令牌');
  await expect(translated).toContainText('下次访问受保护的接口时，网关将校验令牌。');
  await page.getByRole('button', { name: 'English' }).tap();
  await expect(notice).toContainText('Token set for this tab');
  await page.getByRole('button', { name: 'Use plain text' }).tap();
  const draft = '{"providers":';
  await page.getByRole('textbox', { name: 'Backup JSON' }).fill(draft);
  await page.getByRole('button', { name: 'Validate backup' }).tap();
  await expect(notice).toContainText('Validation failed');
  await page.getByRole('button', { name: '简体中文' }).tap();
  await expect(translated).toContainText('校验失败');
  const warning = 'JSON 格式无效。请检查逗号、引号和括号。';
  await expect(translated).toContainText(warning);
  await expect(page.getByRole('main').getByRole('alert')).toContainText(warning);
  await expect(page.getByRole('textbox', { name: '备份 JSON' })).toHaveValue(draft);
  await page.getByRole('button', { name: '关闭通知' }).tap();
  await expect(translated).toHaveCount(0);
  await expect(page.getByRole('main').getByRole('alert')).toContainText(warning);
  await page.getByRole('button', { name: 'English' }).tap();
  await expect(page.getByRole('main').getByRole('alert')).toContainText('Invalid JSON.');
  await expect(page.getByRole('textbox', { name: 'Backup JSON' })).toHaveValue(draft);
});

test('TC_024 - a live notification leaves the last action readable, focusable and tappable', async ({
  page,
  gateway,
}) => {
  await page.clock.install();
  await page.goto(BASE_URL + '/library?module=samples');
  const remove = page.getByRole('button', { name: 'Delete module', exact: true });
  await expect(remove).toBeEnabled();
  const access = page.getByRole('button', { name: /Access ·/ });
  await access.tap();
  await page.getByLabel('Gateway token', { exact: true }).fill(gateway.token);
  await page.getByRole('button', { name: 'Set token', exact: true }).tap();
  const notice = page.getByRole('region', { name: 'Notifications' });
  await expect(notice).toContainText('Token set for this tab');
  for (const [width, height] of [
    [1440, 900],
    [768, 1024],
    [390, 844],
  ]) {
    await page.setViewportSize({ width, height });
    await expect
      .poll(
        async () => {
          await remove.evaluate((el) => el.scrollIntoView({ block: 'end' }));
          const action = await remove.boundingBox(),
            message = await notice.boundingBox();
          return !!(action && message && action.y + action.height <= message.y);
        },
        { message: 'notification above last action at ' + width },
      )
      .toBe(true);
    await expect(notice).toBeVisible();
  }
  await remove.focus();
  await expect(remove).toBeFocused();
  await remove.tap();
  const confirm = page.getByRole('dialog', { name: 'Delete module' });
  await expect(confirm).toBeVisible();
  await expect(notice).toHaveCount(0);
  await confirm.getByRole('button', { name: 'Cancel' }).tap();
  await expect(confirm).toBeHidden();
  await expect(remove).toBeEnabled();
});

test('TC_024 - restore a visible focus target when the navigation changes layout', async ({
  page,
  gateway,
}) => {
  await page.clock.install();
  await page.goto(BASE_URL + '/library');
  const main = page.getByRole('main');
  const menu = page.getByRole('button', { name: 'Open navigation' });
  const notice = page.getByRole('button', { name: 'Close notification' });
  const access = page.getByRole('button', { name: /Access ·/ });
  const narrow = { width: 390, height: 844 },
    wide = { width: 1440, height: 900 };
  await expect(access).toBeEnabled();
  await access.press('Enter');
  await page.getByLabel('Gateway token', { exact: true }).fill(gateway.token);
  await page.getByRole('button', { name: 'Set token' }).press('Enter');
  await menu.focus();
  await page.keyboard.press('Alt+t');
  await expect(notice).toBeFocused();
  await page.setViewportSize(wide);
  await expect(menu).toBeHidden();
  await notice.press('Escape');
  await expect(main).toBeFocused();
  await access.press('Enter');
  await page.getByRole('button', { name: 'Clear token' }).press('Enter');
  await page.getByRole('link', { name: 'Connections', exact: true }).focus();
  await page.keyboard.press('Alt+t');
  await expect(notice).toBeFocused();
  await page.setViewportSize(narrow);
  await expect(menu).toBeVisible();
  await notice.press('Escape');
  await expect(main).toBeFocused();
  await menu.press('Enter');
  const panel = page.getByRole('dialog', { name: 'Workspaces' });
  await expect(panel).toBeVisible();
  await page.setViewportSize(wide);
  await expect(menu).toBeHidden();
  await page.keyboard.press('Escape');
  await expect(panel).toBeHidden();
  await expect(main).toBeFocused();
});

test('TC_024 - notification reflow does not return to a field the operator scrolled past', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 500 });
  await page.goto(BASE_URL + '/recovery');
  await page.getByLabel('Import JSON file').setInputFiles({
    name: 'invalid.json',
    mimeType: 'application/json',
    buffer: Buffer.from('{"providers":'),
  });
  const notice = page.getByRole('region', { name: 'Notifications' });
  await expect(notice).toBeVisible();
  const short = (await notice.boundingBox())!.height;
  await page.getByRole('button', { name: 'Use plain text' }).click();
  const input = page.getByRole('textbox', { name: 'Backup JSON' });
  await input.fill('{"ok":');
  const target = page.getByRole('button', { name: 'Clear document' });
  await target.focus();
  await expect(target).toBeInViewport({ ratio: 1 });
  await page.evaluate(() => window.scrollTo(0, 0));
  await expect(target).not.toBeInViewport();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect.poll(async () => (await notice.boundingBox())?.height).toBeGreaterThan(short);
  await expect(
    page.getByRole('heading', { name: 'Backup & restore', exact: true }),
  ).toBeInViewport();
  await expect(target).toBeFocused();
  await expect(target).not.toBeInViewport();
  await expect(input).toHaveValue('{"ok":');
});
