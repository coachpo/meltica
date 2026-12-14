import type { Page } from '@playwright/test';
import { createHash } from 'node:crypto';
import { barrier } from '../scripts/testing/barrier';
import { test, expect, BASE_URL } from './test-helpers';

test.use({ viewport: { width: 1440, height: 940 }, locale: 'en-US' });

async function enter(page: Page, token: string) {
  await page.goto(BASE_URL);
  await page.getByRole('button', { name: '简体中文' }).click();
  await expect(page.getByRole('heading', { name: '运行概览' })).toBeVisible();
  await page.reload();
  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
  await page.getByRole('button', { name: '访问授权 · 未设置令牌' }).click();
  await page.getByLabel('网关令牌', { exact: true }).fill(token);
  await page.getByRole('button', { name: '设置令牌', exact: true }).click();
  await expect(page.getByRole('button', { name: '访问授权 · 已设置令牌' })).toBeVisible();
}

test('TC_027 - configure a provider and operate a dry-run instance in Simplified Chinese', async ({
  page,
  gateway,
  request,
}) => {
  await enter(page, gateway.token);
  const name = 'l10n-books',
    id = '本地演练';
  await page.getByRole('link', { name: '交易连接', exact: true }).click();
  await page.getByRole('button', { name: '添加连接' }).click();
  const provider = page.getByRole('dialog', { name: '添加连接' });
  await provider.getByRole('combobox', { name: '适配器', exact: true }).selectOption('binance');
  const createProvider = provider.getByRole('button', { name: '创建连接' });
  await createProvider.click();
  const input = provider.getByRole('textbox', { name: '连接名称' });
  await expect(input).toHaveAttribute('aria-invalid', 'true');
  await expect(provider.getByText('请填写连接名称。', { exact: true }).first()).toBeVisible();
  await input.fill(name);
  await createProvider.click();
  await page.getByRole('button', { name: '启动连接 ' + name }).click();
  await page
    .getByRole('dialog', { name: '启动连接' })
    .getByRole('button', { name: '启动连接' })
    .click();
  await expect(page.getByRole('button', { name: '停止连接 ' + name })).toBeVisible({
    timeout: 10000,
  });
  await page.getByRole('tab', { name: '余额' }).click();
  await expect(page.getByRole('link', { name: '核对账户与划转' })).toBeVisible();
  await page.getByRole('link', { name: '策略实例', exact: true }).click();
  await page.getByRole('button', { name: '创建实例' }).click();
  const form = page.getByRole('dialog', { name: '创建策略实例' });
  await form.getByRole('textbox', { name: '实例 ID' }).fill(id);
  await form.getByRole('combobox', { name: '策略', exact: true }).selectOption('observer');
  await form.getByRole('checkbox', { name: new RegExp(name) }).check();
  await form.getByRole('checkbox', { name: 'BTC-USDT' }).check();
  await form.getByRole('button', { name: '核对实例' }).click();
  const review = page.getByRole('dialog', { name: '核对实例' });
  await expect(review).toContainText('只演练');
  await review.getByRole('button', { name: '创建实例' }).click();
  const read = async () =>
    (await request.get(gateway.url + '/strategy/instances/' + encodeURIComponent(id))).json();
  await page.getByRole('button', { name: '启动实例 ' + id }).click();
  const launch = page.getByRole('dialog', { name: '启动实例' });
  await expect(launch).toContainText('只演练');
  await launch.getByRole('button', { name: '启动实例' }).click();
  await expect(page.getByRole('button', { name: '停止实例 ' + id })).toBeVisible();
  expect(await read()).toMatchObject({
    id,
    running: true,
    strategy: { config: { dry_run: true } },
    scope: { [name]: { symbols: ['BTC-USDT'] } },
  });
  await page.getByRole('tab', { name: '订单', exact: true }).click();
  await expect(page.getByText('没有匹配的订单')).toBeVisible();
  await page.getByRole('tab', { name: '成交记录', exact: true }).click();
  await expect(page.getByText('暂无成交记录')).toBeVisible();
  await page.getByRole('button', { name: '停止实例 ' + id }).click();
  await page
    .getByRole('dialog', { name: '停止实例' })
    .getByRole('button', { name: '停止实例' })
    .click();
  await expect(page.getByRole('button', { name: '启动实例 ' + id })).toBeVisible();
  expect((await read()).running).toBe(false);
  await page.getByRole('button', { name: 'English' }).click();
  await page.reload();
  await expect(page.getByRole('heading', { name: id })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Start instance ' + id })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Access · no token' })).toBeVisible();
});

test('TC_027 - stage, refresh and read a Unicode revision without translating identifiers', async ({
  page,
  gateway,
  request,
}) => {
  await enter(page, gateway.token);
  await page.getByRole('link', { name: '策略库', exact: true }).click();
  await page.getByRole('button', { name: '注册模块' }).click();
  const form = page.getByRole('dialog', { name: '注册策略模块' });
  const src =
    'module.exports = {metadata:{name:"local-zh",tag:"稳定",displayName:"本地示例",config:[],events:["Trade"]},create(){return {onTrade(){}}}};';
  const hash = 'sha256:' + createHash('sha256').update(src).digest('hex');
  await form.getByRole('button', { name: '使用纯文本' }).click();
  await form.getByRole('textbox', { name: '策略 JavaScript 源码' }).fill(src);
  await form.getByRole('button', { name: '核对模块' }).click();
  const stage = page.getByRole('dialog', { name: '将版本写入注册表' });
  await expect(stage.getByText(hash)).toBeVisible();
  await stage.getByRole('button', { name: '写入注册表' }).click();
  await expect(page.getByText('注册表有待加载的更改')).toBeVisible();
  await page.getByRole('button', { name: '核对刷新范围', exact: true }).click();
  await page
    .getByRole('dialog', { name: '刷新运行时' })
    .getByRole('button', { name: '核对刷新范围' })
    .click();
  const approval = page.getByRole('dialog', { name: '确认刷新运行时' });
  await expect(approval).toContainText('local-zh');
  await approval.getByRole('button', { name: '刷新运行时' }).click();
  await page
    .getByRole('dialog', { name: '刷新结果' })
    .getByRole('button', { name: '完成' })
    .click();
  await page.getByRole('link', { name: '本地示例', exact: true }).click();
  await expect(page.getByRole('heading', { name: '本地示例', exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: /稳定/ })).toBeVisible();
  await page.getByRole('button', { name: '查看源码', exact: true }).click();
  await expect(page.getByRole('button', { name: '复制源码' })).toBeVisible();
  const viewer = page.getByRole('dialog');
  await viewer.getByRole('button', { name: '在文档中查找' }).click();
  const search = viewer.getByRole('textbox', { name: '查找', exact: true });
  await expect(search).toBeFocused();
  await search.fill('稳定');
  await expect(viewer.getByRole('button', { name: '下一个', exact: true })).toBeEnabled();
  await expect(viewer.getByRole('textbox', { name: '替换' })).toHaveCount(0);
  await search.press('Escape');
  await expect(search).toHaveCount(0);
  await expect(viewer.getByRole('textbox')).toHaveAttribute('aria-readonly', 'true');
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: '查看使用情况' }).click();
  await expect(page.getByRole('dialog', { name: '版本使用情况' })).toBeVisible();
  const response = await request.get(
    gateway.url + '/strategies/modules/' + encodeURIComponent('local-zh:稳定') + '/source',
  );
  expect(response.status()).toBe(200);
  expect(response.headers()['content-type']).toContain('text/plain');
  expect((await response.body()).toString('utf8')).toBe(src);
});

test('TC_027 - edit limits while halted and restore a sanitized snapshot in Chinese', async ({
  page,
  gateway,
  request,
}) => {
  await enter(page, gateway.token);
  const risk = async () => (await request.get(gateway.url + '/risk/limits')).json();
  await page.getByRole('link', { name: '风险控制', exact: true }).click();
  await page.getByRole('button', { name: '停止新单', exact: true }).click();
  await page
    .getByRole('dialog', { name: '停止现货新单？' })
    .getByRole('button', { name: '停止新单' })
    .click();
  await page.getByRole('button', { name: '编辑限制' }).click();
  const limits = page.getByRole('dialog', { name: '编辑风险限制' });
  await limits.getByRole('textbox', { name: '信号最大时长', exact: true }).fill('1m30s');
  await limits.getByRole('button', { name: '核对更改' }).click();
  await page
    .getByRole('dialog', { name: '核对风险限制变更' })
    .getByRole('button', { name: '应用限制' })
    .click();
  await expect(limits).toBeHidden();
  expect(await risk()).toMatchObject({
    state: { halted: true },
    limits: { preTrade: { maxSignalAge: '1m30s' } },
  });
  await page.getByRole('link', { name: '备份与恢复', exact: true }).click();
  const pending = page.waitForEvent('download');
  await page.getByRole('button', { name: '下载 JSON' }).click();
  const stream = await (await pending).createReadStream();
  const data: Buffer[] = [];
  for await (const part of stream) data.push(part);
  const bytes = Buffer.concat(data);
  expect(bytes.toString()).not.toMatch(/api_key|api_secret|passphrase/);
  await page
    .getByLabel('导入 JSON 文件')
    .setInputFiles({ name: 'zh.json', mimeType: 'application/json', buffer: bytes });
  await expect(page.getByText('已加载 zh.json')).toBeVisible();
  await page.getByRole('button', { name: '校验备份' }).click();
  const check = page.getByRole('dialog', { name: '核对上下文替换' });
  await check.getByRole('button', { name: '确认恢复内容' }).click();
  const replace = page.getByRole('dialog', { name: '替换网关上下文' });
  await replace.getByRole('button', { name: '替换上下文' }).click();
  await expect(page.getByText('上下文已恢复', { exact: true }).first()).toBeVisible();
  expect((await risk()).state.halted).toBe(true);
  await page.getByRole('link', { name: '风险控制', exact: true }).click();
  await page.getByRole('button', { name: '恢复下单' }).click();
  const lift = page.getByRole('dialog', { name: '解除此次停单？' });
  await lift.getByRole('button', { name: '恢复下单' }).click();
  await expect(lift).toBeHidden();
  expect((await risk()).state.halted).toBe(false);
});

test('TC_027 - retrying the refresh scope reads the actual instances before approval', async ({
  page,
}) => {
  await page.goto(BASE_URL + '/library');
  await page.getByRole('button', { name: '简体中文' }).click();
  await page.setViewportSize({ width: 390, height: 844 });
  const setup = page.getByRole('dialog', { name: '刷新运行时', exact: true });
  const targets = setup.getByRole('textbox', { name: '策略选择器' });
  const approval = page.getByRole('dialog', { name: '确认刷新运行时' });
  const first = barrier();
  let reads = 0;
  let writes = 0;
  page.on('request', (req) => {
    if (req.method() === 'POST') writes++;
  });
  await page.route('**/strategy/instances', async (route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    reads++;
    if (reads > 1) return route.fallback();
    await first.ready;
    await route.fulfill({
      status: 503,
      headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
      json: { error: 'fixture unavailable' },
    });
  });
  try {
    await page.getByRole('button', { name: '刷新运行时', exact: true }).click();
    await targets.fill('observer');
    const review = setup.getByRole('button', { name: '核对刷新范围' });
    await review.hover();
    expect(reads).toBe(0);
    await page.mouse.down();
    await page.mouse.up();
    await expect(setup.getByRole('button', { name: '正在读取实例…' })).toBeDisabled();
    await expect.poll(() => reads).toBe(1);
    await expect(approval).toHaveCount(0);
  } finally {
    first.release();
  }
  const alert = setup.getByRole('alert');
  const retry = setup.getByRole('button', { name: '重试', exact: true });
  await expect(alert).toContainText('无法核对刷新范围');
  await expect(alert).toBeInViewport({ ratio: 1 });
  await expect(retry).toBeInViewport({ ratio: 1 });
  await expect(targets).toHaveValue('observer');
  await expect(approval).toHaveCount(0);
  await retry.click();
  await expect(approval).toContainText('prior-orders');
  expect(reads).toBe(2);
  expect(writes).toBe(0);
});

test('TC_027 - a verified refresh receipt does not wait for an unused instance poll', async ({
  page,
  gateway,
}) => {
  // Keep the overview's cached list fresh until the mutation invalidates it.
  await page.clock.setFixedTime(new Date());
  await enter(page, gateway.token);
  await expect(page.getByRole('link', { name: /prior-orders/ })).toBeVisible();
  await page.getByRole('link', { name: '策略库', exact: true }).click();
  const refresh = page.getByRole('button', { name: '刷新运行时', exact: true });
  await expect(refresh).toBeEnabled();
  const setup = page.getByRole('dialog', { name: '刷新运行时', exact: true });
  const approval = page.getByRole('dialog', { name: '确认刷新运行时' });
  const result = page.getByRole('dialog', { name: '刷新结果' });
  const held = barrier();
  let reads = 0;
  let writes = 0;
  page.on('request', (req) => {
    if (req.method() === 'POST' && new URL(req.url()).pathname === '/strategies/refresh') writes++;
  });
  await page.route('**/strategy/instances', async (route) => {
    if (route.request().method() === 'GET') {
      reads++;
      if (writes) await held.ready;
    }
    await route.fallback();
  });
  try {
    await refresh.click();
    await setup.getByRole('textbox', { name: '策略选择器' }).fill('observer');
    await setup.getByRole('button', { name: '核对刷新范围' }).click();
    await expect(approval).toContainText('prior-orders');
    const receipt = page.waitForResponse(
      (r) => new URL(r.url()).pathname === '/strategies/refresh' && r.request().method() === 'POST',
    );
    await approval.getByRole('button', { name: '刷新运行时' }).click();
    expect((await receipt).status()).toBe(200);
    await expect(result).toContainText('prior-orders');
    await expect(result.getByText('运行时已刷新', { exact: true })).toBeVisible();
    await result.getByRole('button', { name: '完成' }).click();
    expect(reads).toBe(2);
    expect(writes).toBe(1);
  } finally {
    held.release();
  }
  // A five-second poll cannot satisfy the immediate read on re-entry.
  const [next] = await Promise.all([
    page.waitForResponse(
      (r) => new URL(r.url()).pathname === '/strategy/instances' && r.request().method() === 'GET',
      { timeout: 4000 },
    ),
    page.getByRole('link', { name: '策略实例', exact: true }).click(),
  ]);
  expect(next.status()).toBe(200);
  await expect(page.getByRole('link', { name: 'prior-orders', exact: true })).toBeVisible();
});
