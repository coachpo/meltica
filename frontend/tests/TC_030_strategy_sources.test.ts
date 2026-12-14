import type { Page } from '@playwright/test';
import AxeBuilder from '@axe-core/playwright';
import { test, expect, grant, BASE_URL } from './test-helpers';

test.use({ viewport: { width: 1440, height: 960 }, locale: 'en-US' });

async function browse(page: Page, gateway: { url: string; sourceUrl: string; token: string }) {
  await page.goto(BASE_URL + '/library');
  await page.getByRole('link', { name: 'Git sources', exact: true }).first().press('Enter');
  await expect(page.getByRole('button', { name: 'Open Access' })).toBeVisible();
  await grant(page, gateway.token);
  await expect(page.getByText('No Git sources', { exact: true })).toBeVisible();
  const open = page.getByRole('button', { name: 'Add source' });
  await open.click();
  const form = page.getByRole('dialog', { name: 'Add a Git source' });
  const input = form.getByRole('textbox', { name: 'Repository address' });
  await input.fill('https://user@invalid.example/path');
  await form.getByRole('button', { name: 'Add source' }).click();
  await expect(input).toHaveAttribute('aria-invalid', 'true');
  await form.getByRole('button', { name: 'Use official repository' }).click();
  await expect(input).toHaveValue('git@github.com:coachpo/meltica-strategies.git');
  await input.fill(gateway.sourceUrl);
  await form.getByRole('textbox', { name: /Branch, tag/ }).fill('main');
  await form.getByRole('button', { name: 'Add source' }).click();
  await expect(form).toBeHidden();
  await expect(page.getByText('Source added', { exact: true })).toBeVisible();
  await expect(page.getByText('Snapshot available')).toHaveCount(0);
  await page.getByRole('button', { name: 'Sync ' + gateway.sourceUrl }).click();
  await page.getByRole('link', { name: 'Browse Workshop pack' }).click();
  const table = page.getByRole('table', { name: 'Source revisions' });
  await expect(page.getByText('Supported contracts: 1, 2', { exact: true })).toBeVisible();
  await expect(table.getByRole('checkbox')).toHaveCount(4);
  await expect(table.getByText('Contract 2', { exact: true })).toBeVisible();
  await expect(table.getByText('Contract 3', { exact: true })).toBeVisible();
  await expect(table.getByRole('checkbox', { name: /Select future-probe/ })).toBeDisabled();
  await expect(table.getByText('Not compatible')).toBeVisible();
  return table;
}

async function checkScreen(page: Page) {
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth - innerWidth),
  ).toBeLessThanOrEqual(0);
  const result = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa'])
    .analyze();
  expect(result.violations.map((v) => [v.id, v.nodes.map((n) => n.target)])).toEqual([]);
}

test('TC_030 - review exact source bytes, register a batch, refresh and create a stopped pin before removing the source', async ({
  page,
  gateway,
  request,
}) => {
  const table = await browse(page, gateway);
  const root = gateway.url + '/strategies';
  const headers = { Authorization: 'Bearer ' + gateway.token };
  const sources = async () =>
    (await (await request.get(root + '/sources', { headers })).json()).sources;
  const [source] = await sources();
  expect(source).toMatchObject({ name: 'Workshop pack', syncRevision: 1, ref: 'refs/heads/main' });
  const modules = async () => (await (await request.get(root + '/modules')).json()).modules;
  const registry = async () =>
    (await (await request.get(root + '/registry', { headers })).json()).registry;
  await expect(page.getByText(source.commit, { exact: true })).toBeVisible();
  const open = table.getByRole('button', { name: /View source · pulse-index/ }).first();
  await open.press('Enter');
  const script = page.getByRole('dialog', { name: 'Source: pulse-index.js' });
  await expect(script.getByRole('button', { name: 'Copy source' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(open).toBeFocused();
  const first = table.getByRole('checkbox', { name: /Select pulse-index · first/ });
  await first.press('Space');
  const review = page.getByRole('button', { name: 'Review registration' });
  await expect(review).toBeDisabled();
  await page.getByRole('button', { name: 'Include required latest' }).click();
  await expect(table.getByRole('checkbox', { name: /Select pulse-index · second/ })).toBeChecked();
  await review.click();
  const dialog = page.getByRole('dialog', { name: 'Confirm registration' });
  await expect(dialog.getByText(source.commit, { exact: true })).toBeVisible();
  await expect(
    dialog.getByRole('table', { name: 'Alias changes' }).getByText('pulse-index:latest'),
  ).toBeVisible();
  await expect(
    dialog.getByRole('table', { name: 'Selected revisions' }).getByRole('row'),
  ).toHaveCount(3);
  expect((await registry())['pulse-index']).toBeUndefined();
  await dialog.getByRole('button', { name: 'Register revisions' }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText('Revisions registered', { exact: true })).toBeVisible();
  const pending = (await registry())['pulse-index'];
  expect(Object.keys(pending.hashes)).toHaveLength(2);
  expect(pending.tags.latest).toBe(pending.tags.stable);
  expect(pending.hashes[pending.tags.first].contract).toBe(2);
  const hash = pending.tags.latest;
  expect(pending.hashes[hash]).toMatchObject({
    origin: { kind: 'git', repositoryUrl: gateway.sourceUrl, commit: source.commit },
    contract: 1,
    tag: 'second',
  });
  expect((await modules()).some((m: { name: string }) => m.name === 'pulse-index')).toBe(false);
  await page.getByRole('link', { name: 'Return to library' }).click();
  await page.getByRole('button', { name: 'Review refresh', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Refresh runtime' })
    .getByRole('button', { name: 'Review refresh' })
    .click();
  const reload = page.getByRole('dialog', { name: 'Confirm runtime refresh' });
  await expect(reload).toContainText('pulse-index');
  const changes = reload.getByRole('group', { name: 'Catalog changes' });
  await expect(changes.getByText(pending.tags.first, { exact: true })).toBeVisible();
  await expect(changes).toContainText('Contract 2');
  await expect(changes).toContainText('Contract 1');
  await expect(changes).toContainText(source.commit);
  await checkScreen(page);
  await reload.getByRole('button', { name: 'Refresh runtime', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Refresh results' })
    .getByRole('button', { name: 'Done' })
    .click();
  const loaded = page.getByRole('link', { name: 'Pulse recorder', exact: true });
  await expect(loaded).toBeFocused();
  await loaded.press('Enter');
  await expect(page.getByText(source.commit, { exact: true })).toBeVisible();
  await expect(page.getByText(gateway.sourceUrl, { exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'Use this revision' }).click();
  const create = page.getByRole('dialog', { name: 'Create strategy instance' });
  await expect(create.getByText(source.commit, { exact: true })).toBeVisible();
  await create.getByRole('textbox', { name: 'Instance ID' }).fill('from-snapshot');
  await create.getByRole('checkbox', { name: /fixture-books/ }).check();
  await create.getByRole('checkbox', { name: 'BTC-USDT' }).check();
  await create.getByRole('button', { name: 'Review instance' }).click();
  const confirm = page.getByRole('dialog', { name: 'Review instance' });
  await expect(confirm.getByText(gateway.sourceUrl, { exact: true })).toBeVisible();
  await expect(confirm.getByText(hash, { exact: true })).toBeVisible();
  await confirm.getByRole('button', { name: 'Create instance', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'from-snapshot', exact: true })).toBeVisible();
  const instance = async () =>
    (await request.get(gateway.url + '/strategy/instances/from-snapshot')).json();
  const before = await instance();
  expect(before).toMatchObject({ running: false, strategy: { hash, config: { dry_run: true } } });
  await page.goto(BASE_URL + '/library/sources');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Remove Workshop pack' }).click();
  const remove = page.getByRole('dialog', { name: 'Remove this Git source?' });
  await expect(remove.getByText(source.commit, { exact: true })).toBeVisible();
  await remove.getByRole('button', { name: 'Remove source' }).click();
  await expect(page.getByText('No Git sources', { exact: true })).toBeVisible();
  expect(await sources()).toEqual([]);
  expect((await registry())['pulse-index']).toEqual(pending);
  expect(await instance()).toMatchObject({
    originId: before.originId,
    running: false,
    strategy: { hash },
  });
  const code = root + '/modules/pulse-index@' + hash + '/source';
  expect((await request.get(code)).status()).toBe(401);
  expect((await request.get(code, { headers })).status()).toBe(200);
});

test('TC_030 - reject stale re-registration and require an explicit latest move with affected instances', async ({
  page,
  gateway,
  request,
}) => {
  const table = await browse(page, gateway);
  const choose = table.getByRole('checkbox', { name: /Select observer/ });
  const review = page.getByRole('button', { name: 'Review registration' });
  const dialog = page.getByRole('dialog', { name: 'Confirm registration' });
  const register = dialog.getByRole('button', { name: 'Register revisions' });
  const move = page.getByRole('checkbox', { name: 'Move latest for observer' });
  const registry = async () =>
    (await (await request.get(gateway.url + '/strategies/registry')).json()).registry.observer;
  const previous = (await registry()).tags.latest;
  await choose.check();
  await expect(move).not.toBeChecked();
  await review.click();
  await expect(dialog.getByText('Unchanged aliases')).toBeVisible();
  const url = new URL(page.url());
  const source = gateway.url + '/strategies/sources/' + url.searchParams.get('source');
  const headers = { Authorization: 'Bearer ' + gateway.token };
  const revision = (await (await request.get(gateway.url + '/control/revision')).json()).revision;
  const res = await request.post(source + '/sync', {
    headers: { ...headers, 'X-Meltica-Revision': revision },
    data: { syncRevision: 1 },
  });
  expect(res.status()).toBe(200);
  await register.click();
  await expect(
    dialog.getByText('strategy source changed; review its snapshot again'),
  ).toBeVisible();
  await expect(register).toBeDisabled();
  expect(Object.keys((await registry()).hashes)).toHaveLength(1);
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await choose.check();
  await review.click();
  await register.click();
  await expect(page.getByText('Revisions registered', { exact: true })).toBeVisible();
  const kept = await registry();
  expect(kept.tags.latest).toBe(previous);
  expect(kept.tags.shared).not.toBe(previous);
  // Claiming the existing local name takes effect at registration. It
  // restricts reads without publishing any pending runtime code.
  const moduleUrl = gateway.url + '/strategies/modules/observer';
  expect((await request.get(moduleUrl + '/source')).status()).toBe(401);
  expect(await (await request.get(moduleUrl)).json()).toMatchObject({
    sourceRestricted: true,
    selectedRevisionHash: previous,
    origin: { kind: 'local' },
  });
  await choose.check();
  await move.check();
  await review.click();
  await expect(page.getByText('Revisions registered', { exact: true })).toHaveCount(0);
  const impact = dialog.getByRole('table', { name: 'Refresh impact' });
  await expect(impact).toContainText('wallet-user');
  await expect(impact).toContainText('prior-orders');
  await register.click();
  await expect(dialog).toBeHidden();
  expect((await registry()).tags.latest).toBe(kept.tags.shared);
  const instances = (await (await request.get(gateway.url + '/strategy/instances')).json())
    .instances;
  expect(instances).toHaveLength(2);
  for (const i of instances) expect(i).toMatchObject({ strategyHash: previous, running: false });
  await page.getByRole('button', { name: 'Sync Workshop pack' }).click();
  await expect(page.getByText('Revisions registered', { exact: true })).toHaveCount(0);
});

test.describe('Chinese touch workflow', () => {
  test.use({
    viewport: { width: 390, height: 844 },
    hasTouch: true,
    colorScheme: 'dark',
    contextOptions: { reducedMotion: 'reduce' },
  });
  test('TC_030 - manage a source in Chinese and register only the selected versions on a narrow screen', async ({
    page,
    gateway,
  }) => {
    await page.goto(BASE_URL + '/library/sources');
    await page.getByRole('button', { name: '简体中文' }).tap();
    await page.reload();
    await expect(page.getByRole('heading', { name: 'Git 策略来源' })).toBeVisible();
    await page.getByRole('button', { name: '打开访问授权' }).tap();
    await page.getByLabel('网关令牌', { exact: true }).fill(gateway.token);
    await page.getByRole('button', { name: '设置令牌', exact: true }).tap();
    await page.getByRole('button', { name: '添加来源' }).tap();
    const modal = page.getByRole('dialog', { name: '添加 Git 来源' });
    await modal.getByRole('textbox', { name: '仓库地址' }).fill(gateway.sourceUrl);
    await modal.getByRole('button', { name: '添加来源' }).tap();
    await page.getByRole('button', { name: '同步 ' + gateway.sourceUrl }).tap();
    await page.getByRole('link', { name: '查看 Workshop pack 的快照' }).tap();
    await expect(page.getByText('不兼容', { exact: true })).toBeVisible();
    await checkScreen(page);
    await page.getByRole('searchbox', { name: '按策略、别名或哈希筛选' }).fill('pulse-index');
    await page.getByRole('button', { name: '选择全部匹配的可登记版本' }).tap();
    await expect(page.getByText('已选 2 个', { exact: true })).toBeVisible();
    await page.getByRole('button', { name: '核对登记' }).tap();
    const confirm = page.getByRole('dialog', { name: '确认登记' });
    await expect(confirm).toContainText('将名称绑定到此发布者');
    await expect(confirm).not.toContainText('observer');
    await checkScreen(page);
    await confirm.getByRole('button', { name: '登记版本' }).tap();
    await expect(page.getByText('版本已登记', { exact: true })).toBeVisible();
    await page.getByRole('link', { name: '返回策略库' }).tap();
    await expect(page.getByText('注册表有待加载的更改')).toBeVisible();
    await checkScreen(page);
  });
});

test('TC_030 - expire the private preview on a rejected write without losing the manually loaded document', async ({
  page,
  gateway,
  request,
}) => {
  const table = await browse(page, gateway);
  await table.getByRole('checkbox', { name: /Select pulse-index · second/ }).check();
  await page.getByRole('button', { name: 'Review registration' }).click();
  await page.getByRole('button', { name: 'Register revisions' }).click();
  await page.getByRole('link', { name: 'Return to library' }).click();
  const headers = { Authorization: 'Bearer ' + gateway.token };
  const sources = gateway.url + '/strategies/sources';
  const [source] = (await (await request.get(sources, { headers })).json()).sources;
  const registry = (
    await (await request.get(gateway.url + '/strategies/registry', { headers })).json()
  ).registry;
  const hash = registry['pulse-index'].tags.latest;
  const script = await request.get(sources + '/' + source.id + '/script', {
    headers,
    params: { commit: source.commit, name: 'pulse-index', hash },
  });
  expect(script.status()).toBe(200);
  await page.getByRole('button', { name: 'Register module' }).click();
  const editor = page.getByRole('dialog', { name: 'Register strategy module' });
  await editor.locator('input[type=file]').setInputFiles({
    name: 'operator-input.js',
    mimeType: 'text/javascript',
    buffer: await script.body(),
  });
  await expect(editor.getByText(/Loaded operator-input.js/)).toBeVisible();
  await editor.getByRole('button', { name: 'Review module' }).click();
  const confirm = page.getByRole('dialog', { name: 'Stage this revision' });
  await expect(confirm.getByText(gateway.sourceUrl, { exact: true })).toBeVisible();
  await page.route('**/strategies/modules?review=*', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    return route.fulfill({
      status: 401,
      headers: { 'Access-Control-Allow-Origin': BASE_URL },
      json: { error: 'missing or invalid bearer token' },
    });
  });
  await confirm.getByRole('button', { name: 'Stage revision' }).click();
  await expect(confirm).toHaveCount(0);
  await expect(page.getByText(gateway.sourceUrl, { exact: true })).toHaveCount(0);
  await expect(editor.getByText(/Loaded operator-input.js/)).toBeVisible();
  await expect(
    page.getByRole('button', { name: 'Access · no token', includeHidden: true }),
  ).toHaveCount(1);
});

test('TC_030 - the first registration moves from an empty library to pending review, not a second upload', async ({
  page,
  gateway,
  request,
}) => {
  const registry = await (await request.get(gateway.url + '/strategies/registry')).json();
  expect(Object.keys(registry.registry)).toContain('samples');
  const initial = {
    registry: {},
    registryRevision: 'sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a',
    usage: [],
  };
  let phase = 'empty';
  const headers = { 'Access-Control-Allow-Origin': BASE_URL };
  await page.route(
    (url) => url.pathname === '/strategies/modules',
    (route) =>
      phase === 'loaded'
        ? route.fallback()
        : route.fulfill({ headers, json: { modules: [], offset: 0, total: 0 } }),
  );
  await page.route(
    (url) => url.pathname === '/strategies/registry',
    (route) =>
      phase === 'loaded'
        ? route.fallback()
        : route.fulfill({ headers, json: phase === 'empty' ? initial : registry }),
  );
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(BASE_URL + '/library');
  await expect(page.getByRole('heading', { name: 'Register your first strategy' })).toBeVisible();
  const git = page.getByRole('link', { name: 'Git sources', exact: true });
  await expect(git).toHaveCount(1);
  await expect(git).toHaveAttribute('href', '/library/sources');
  await expect(page.getByRole('searchbox')).toHaveCount(0);
  await checkScreen(page);
  const register = page.getByRole('button', { name: 'Register module', exact: true });
  await register.press('Enter');
  await expect(page.getByRole('dialog', { name: 'Register strategy module' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(register).toBeFocused();
  phase = 'staged';
  await page.getByRole('button', { name: 'Reload library' }).click();
  await expect(page.getByRole('group', { name: 'Staged changes · samples' })).toContainText(
    'not loaded',
  );
  await expect(
    page.getByText(
      'Review and confirm a runtime refresh to make the registered revisions available.',
    ),
  ).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Register your first strategy' })).toHaveCount(0);
  await expect(git).toHaveCount(1);
  await expect(page.getByRole('searchbox')).toHaveCount(0);
  await page.getByRole('button', { name: '简体中文' }).click();
  await expect(page.getByText('核对并确认刷新运行时后，即可使用已登记的修订。')).toBeVisible();
  await checkScreen(page);
  await page.getByRole('button', { name: 'English' }).click();
  phase = 'loaded';
  await page.getByRole('button', { name: 'Reload library' }).click();
  await expect(page.getByRole('table', { name: 'Strategy modules' })).toContainText('samples');
  await page.getByRole('searchbox', { name: 'Exact strategy name' }).fill('missing-strategy');
  await page.getByRole('button', { name: 'Apply filters' }).press('Enter');
  await expect(page.getByText('No matching modules', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Reset filters' }).click();
  await expect(page.getByRole('table', { name: 'Strategy modules' })).toContainText('samples');
});
