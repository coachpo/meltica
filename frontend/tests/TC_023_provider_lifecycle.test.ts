import { test, expect, BASE_URL, grant } from './test-helpers';
test('TC_023 - configure, start, inspect and remove a test-only provider via its adapter', async ({
  page,
  gateway,
}) => {
  await page.goto(BASE_URL + '/connections/adapters');
  await grant(page, gateway.token);
  await page
    .locator('section')
    .filter({ has: page.getByRole('heading', { name: 'Binance Spot' }) })
    .getByRole('link', { name: 'Add provider' })
    .click();
  const form = page.getByRole('dialog', { name: 'Add provider' });
  await form.getByRole('textbox', { name: 'Provider name' }).fill('operator-books');
  await form.getByRole('textbox', { name: 'Snapshot depth' }).fill('50');
  await form.getByRole('button', { name: 'Create provider' }).click();
  await expect(page.getByRole('heading', { name: 'operator-books' })).toBeVisible();
  const start = page.getByRole('button', { name: 'Start provider operator-books' });
  await start.click();
  const opening = page.getByRole('dialog', { name: 'Start provider' });
  await opening.getByRole('button', { name: 'Start provider' }).click();
  const stop = page.getByRole('button', { name: 'Stop provider operator-books' });
  await expect(stop).toBeVisible({ timeout: 10000 });
  const instrument = page.getByRole('listbox', { name: 'Instrument', exact: true });
  await expect(instrument).toHaveValue('BTC-USDT');
  await expect(page.getByRole('strong').filter({ hasText: 'BTC-USDT' })).toBeVisible();
  await instrument.selectOption('ETH-USDT');
  await expect(page.getByRole('strong').filter({ hasText: 'ETH-USDT' })).toBeVisible();
  await page.getByRole('tab', { name: 'Balances' }).click();
  await expect(page.getByRole('link', { name: 'Check account and transfers' })).toBeVisible();
  await stop.click();
  await page
    .getByRole('dialog', { name: 'Stop provider' })
    .getByRole('button', { name: 'Stop provider' })
    .click();
  await expect(start).toBeEnabled();
  await page.getByRole('button', { name: 'Edit settings' }).click();
  const editing = page.getByRole('dialog', { name: 'Edit provider' });
  const depth = editing.getByRole('textbox', { name: 'Snapshot depth' });
  await expect(depth).toHaveValue('50');
  await depth.fill('100');
  await editing.getByRole('button', { name: 'Review changes' }).click();
  await page
    .getByRole('dialog', { name: 'Replace provider settings' })
    .getByRole('button', { name: 'Save provider' })
    .click();
  await expect(editing).toBeHidden();
  await page.getByRole('tab', { name: 'Settings' }).click();
  await expect(page.getByText('100', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Delete provider' }).click();
  const removal = page.getByRole('dialog', { name: 'Delete provider' });
  await expect(removal).toContainText('balance history');
  await expect(removal).toContainText('original connection name and account');
  await page
    .getByRole('dialog', { name: 'Delete provider' })
    .getByRole('button', { name: 'Delete provider' })
    .click();
  await expect(page.getByRole('heading', { name: 'Connections' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'fixture-books' })).toBeVisible();
  await expect(page.getByRole('link', { name: 'operator-books' })).toHaveCount(0);
});

const connection = '/providers/fixture-books';
const detailPath = '/connections?provider=fixture-books';

test('TC_023 - do not let an unrelated detail change the target or empty provider reports hide dependents', async ({
  page,
  gateway,
}) => {
  let wrong = true;
  await page.route(
    (url) => url.pathname === connection || url.pathname === '/providers',
    async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      const list = new URL(route.request().url()).pathname === '/providers';
      const response = await route.fetch({
        url:
          gateway.url + (list ? '/providers' : wrong ? '/providers/fixture-account' : connection),
        maxRedirects: 0,
      });
      const body = await response.json();
      if (!wrong)
        for (const row of list ? body.providers : [body]) {
          if (row.name === 'fixture-books') {
            delete row.dependentInstances;
            delete row.dependentInstanceCount;
          }
        }
      await route.fulfill({ response, json: body });
    },
  );
  await page.goto(BASE_URL + detailPath);
  await expect(page.getByText('Provider unavailable', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Edit settings' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: /provider fixture-account/ })).toHaveCount(0);
  wrong = false;
  await page.goto(BASE_URL + '/connections');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Stop provider fixture-books' }).click();
  const dialog = page.getByRole('dialog', { name: 'Stop provider' });
  await expect(dialog).toContainText('Cannot confirm instance dependencies.');
  await expect(dialog.getByRole('button', { name: 'Stop provider' })).toBeDisabled();
});

test('TC_023 - public-only creation with a mismatched reply keeps its draft without another POST', async ({
  page,
  gateway,
  request,
}) => {
  const name = 'saved-public';
  let writes = 0;
  await page.route(
    (url) => url.pathname === '/providers',
    async (route) => {
      if (route.request().method() !== 'POST') return route.fallback();
      writes++;
      const response = await route.fetch({ url: gateway.url + '/providers', maxRedirects: 0 });
      expect(response.status()).toBe(202);
      const item = await response.json();
      expect(item.name).toBe(name);
      await route.fulfill({ response, json: { ...item, name: 'fixture-account' } });
    },
  );
  await page.goto(BASE_URL + '/connections/adapters');
  await grant(page, gateway.token);
  await page
    .locator('section')
    .filter({ has: page.getByRole('heading', { name: 'Binance Spot' }) })
    .getByRole('link', { name: 'Add provider' })
    .click();
  const form = page.getByRole('dialog', { name: 'Add provider' });
  const field = form.getByRole('textbox', { name: 'Provider name' });
  await field.fill(name);
  const submit = form.getByRole('button', { name: 'Create provider' });
  await submit.click();
  await expect(form.getByText('Action not confirmed')).toBeVisible();
  await expect(field).toHaveValue(name);
  await expect(submit).toBeDisabled();
  await field.press('Enter');
  await expect(page).not.toHaveURL(/provider=fixture-account/);
  expect((await (await request.get(gateway.url + '/providers/' + name)).json()).status).toBe(
    'pending',
  );
  expect(writes).toBe(1);
});

test('TC_023 - re-review an unchanged connection after a stale approval without losing the edit', async ({
  page,
  gateway,
  request,
}) => {
  await page.goto(BASE_URL + detailPath);
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Edit settings' }).click();
  const form = page.getByRole('dialog', { name: 'Edit provider' });
  const depth = form.getByRole('textbox', { name: 'Snapshot depth' });
  await depth.fill('100');
  const review = form.getByRole('button', { name: 'Review changes' });
  const confirm = page.getByRole('dialog', { name: 'Replace provider settings' });
  const submit = confirm.getByRole('button', { name: 'Save provider' });
  await review.click();
  await expect(submit).toBeEnabled();
  const independent = await request.post(gateway.url + '/providers', {
    headers: { authorization: 'Bearer ' + gateway.token },
    maxRedirects: 0,
    data: { name: 'unrelated', adapter: { identifier: 'binance', config: {} }, enabled: false },
  });
  expect(independent.status()).toBe(202);
  const attempts: string[] = [];
  page.on('request', (req) => {
    if (req.method() === 'PUT' && new URL(req.url()).pathname === connection)
      attempts.push(req.headers()['x-meltica-revision']);
  });
  await submit.click();
  await expect(confirm).toContainText('gateway state changed; review this action again');
  await expect(submit).toBeDisabled();
  await confirm.getByRole('button', { name: 'Cancel' }).click();
  await expect(depth).toHaveValue('100');
  await review.click();
  await submit.click();
  await expect(form).toBeHidden();
  expect(attempts).toHaveLength(2);
  expect(attempts[1]).not.toBe(attempts[0]);
  const current = await (await request.get(gateway.url + connection)).json();
  expect(current.settings.snapshot_depth).toBe(100);
  expect(current.running).toBe(false);
});

test('TC_023 - a stored edit and a rejected startup are not an invitation to submit twice', async ({
  page,
  gateway,
  request,
}) => {
  let writes = 0;
  await page.route(
    (url) => url.pathname === connection,
    async (route) => {
      if (route.request().method() !== 'PUT') return route.fallback();
      writes++;
      const input = route.request().postDataJSON();
      expect(input.enabled).toBe(true);
      const response = await route.fetch({
        url: gateway.url + connection,
        maxRedirects: 0,
        postData: { ...input, enabled: false },
      });
      expect(response.status()).toBe(200);
      const { name, identifier, revision, status, pendingStop } = await response.json();
      await route.fulfill({
        response,
        status: 409,
        json: {
          status: 'error',
          error: 'provider_start_incomplete',
          message: 'provider settings saved; startup not accepted',
          details: {
            contextState: 'ready',
            providerChange: {
              stage: 'startup',
              name,
              identifier,
              revision,
              status,
              pendingStop,
              dependents: [],
            },
          },
        },
      });
    },
  );
  await page.goto(BASE_URL + detailPath);
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Edit settings' }).click();
  const form = page.getByRole('dialog', { name: 'Edit provider' });
  await form.getByRole('textbox', { name: 'Snapshot depth' }).fill('200');
  await form.getByRole('checkbox', { name: 'Request startup after saving' }).check();
  await form.getByRole('button', { name: 'Review changes' }).click();
  const dialog = page.getByRole('dialog', { name: 'Replace provider settings' });
  const submit = dialog.getByRole('button', { name: 'Save provider' });
  await submit.click();
  await expect(dialog.getByRole('alert')).toContainText('Settings saved. Startup not accepted.');
  const current = await (await request.get(gateway.url + connection)).json();
  expect(current.status).toBe('stopped');
  expect(current.settings.snapshot_depth).toBe(200);
  await expect(dialog).toContainText(current.revision);
  await expect(submit).toBeDisabled();
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(form.getByRole('button', { name: 'Review changes' })).toBeDisabled();
  expect(writes).toBe(1);
});

for (const phase of ['final read', 'write reply'] as const)
  test(
    'TC_023 - access changes during the ' + phase + ' of a provider edit',
    async ({ page, gateway }) => {
      const path = '/providers/fixture-account';
      await page.goto(BASE_URL + '/connections?provider=fixture-account');
      await grant(page, gateway.token);
      await page.getByRole('button', { name: 'Edit settings' }).click();
      const edit = page.getByRole('dialog', { name: 'Edit provider' });
      await edit
        .getByRole('checkbox', { name: 'Clear stored credentials before applying these settings' })
        .check();
      await edit.getByRole('checkbox', { name: 'Request startup after saving' }).check();
      await edit.getByRole('button', { name: 'Review changes' }).click();
      const dialog = page.getByRole('dialog', { name: 'Replace provider settings' });
      const submit = dialog.getByRole('button', { name: 'Save provider' });
      await expect(submit).toBeEnabled();
      let release!: () => void;
      const wait = new Promise<void>((done) => {
        release = done;
      });
      let held = false,
        writes = 0;
      await page.route(
        (url) => url.pathname === path,
        async (route) => {
          if (route.request().method() === 'PUT') {
            writes++;
            if (phase === 'final read') return route.abort('failed');
            const input = route.request().postDataJSON();
            const response = await route.fetch({
              url: gateway.url + path,
              maxRedirects: 0,
              postData: { ...input, enabled: false },
            });
            expect(response.status()).toBe(200);
            const { name, identifier, revision, status, pendingStop } = await response.json();
            held = true;
            await wait;
            return route.fulfill({
              response,
              status: 409,
              json: {
                status: 'error',
                error: 'provider_start_incomplete',
                message: 'provider settings saved; startup not accepted',
                details: {
                  contextState: 'ready',
                  providerChange: {
                    stage: 'startup',
                    name,
                    identifier,
                    revision,
                    status,
                    pendingStop,
                    dependents: [],
                  },
                },
              },
            });
          }
          if (phase === 'write reply' || route.request().method() !== 'GET' || held)
            return route.fallback();
          held = true;
          const response = await route.fetch({ url: gateway.url + path, maxRedirects: 0 });
          await wait;
          await route.fulfill({ response });
        },
      );
      try {
        await submit.click();
        await expect.poll(() => held).toBe(true);
        await page.route(
          (url) => url.pathname === '/transfers/impact',
          (route) =>
            route.request().method() !== 'GET'
              ? route.fallback()
              : route.fulfill({
                  status: 401,
                  headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
                  json: { error: 'missing or invalid bearer token' },
                }),
        );
        // Only a rejection of a protected read can revoke this token.
        await page.evaluate(() => {
          window.dispatchEvent(new Event('offline'));
          window.dispatchEvent(new Event('online'));
        });
        await expect(dialog.getByRole('alert')).toContainText('Access changed.');
      } finally {
        release();
      }
      await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeEnabled();
      await expect(submit).toBeDisabled();
      if (phase === 'write reply') {
        await expect(dialog.getByRole('alert')).toContainText(
          'Settings saved. Startup not accepted.',
        );
        await dialog.getByRole('button', { name: 'Cancel' }).click();
        await expect(edit.getByRole('alert')).toContainText(
          'Settings saved. Startup not accepted.',
        );
        await expect(edit.getByRole('button', { name: 'Review changes' })).toBeDisabled();
        expect(writes).toBe(1);
      } else expect(writes).toBe(0);
    },
  );

test('TC_023 - report the exact dependent and leave disconnect incomplete on a failed cleanup', async ({
  page,
  gateway,
  request,
}) => {
  const active = await (await request.get(gateway.url + connection)).json();
  const row = await (await request.get(gateway.url + '/strategy/instances/prior-orders')).json();
  let posts = 0;
  await page.route(
    (url) => url.pathname === connection + '/stop',
    async (route) => {
      if (route.request().method() !== 'POST') return route.fallback();
      posts++;
      await route.fulfill({
        status: 409,
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: {
          status: 'error',
          error: 'provider_stop_incomplete',
          message: 'stop incomplete; check the provider and dependent instances',
          details: {
            contextState: 'ready',
            providerChange: {
              stage: 'dependents',
              name: active.name,
              identifier: active.identifier,
              revision: active.revision,
              status: active.status,
              pendingStop: false,
              dependents: [
                {
                  id: row.id,
                  originId: row.originId,
                  running: false,
                  pendingStop: true,
                  attempted: true,
                },
              ],
            },
          },
        },
      });
    },
  );
  await page.goto(BASE_URL + '/connections');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: '简体中文' }).click();
  const label = page.getByRole('button', { name: '停止连接 fixture-books' });
  await label.click();
  const dialog = page.getByRole('dialog');
  const confirm = dialog.getByRole('button', { name: '停止连接', exact: true });
  await confirm.click();
  const notice = dialog.getByRole('alert');
  await expect(notice).toContainText('未完成依赖清理，连接未变更。');
  await expect(notice).toContainText(row.id);
  await expect(notice).toContainText(row.originId);
  await expect(notice).toContainText('本地已停，清理或持久化未确认');
  await expect(notice).toContainText('运行中');
  await expect(confirm).toBeDisabled();
  expect(posts).toBe(1);
});

test('TC_023 - a late public creation receipt must not redirect a later editor', async ({
  page,
  gateway,
  request,
}) => {
  await page.goto(BASE_URL + '/instances');
  await grant(page, gateway.token);
  const connections = page.getByRole('link', { name: 'Connections', exact: true });
  const add = page.getByRole('button', { name: 'Add provider' });
  await connections.click();
  await add.click();
  const form = page.getByRole('dialog', { name: 'Add provider' });
  const field = form.getByRole('textbox', { name: 'Provider name' });
  await field.fill('original-connection');
  await form.getByRole('combobox', { name: 'Adapter', exact: true }).selectOption('binance');
  let release!: () => void;
  const wait = new Promise<void>((done) => {
    release = done;
  });
  let created = 0;
  await page.route(
    (url) => url.pathname === '/providers',
    async (route) => {
      if (route.request().method() !== 'POST') return route.fallback();
      const response = await route.fetch({ url: gateway.url + '/providers', maxRedirects: 0 });
      expect(response.status()).toBe(202);
      created++;
      await wait;
      await route.fulfill({ response });
    },
  );
  try {
    await form.getByRole('button', { name: 'Create provider' }).click();
    await expect.poll(() => created).toBe(1);
    await page.goBack();
    await expect(
      page.getByRole('heading', { name: 'Strategy instances', exact: true }),
    ).toBeVisible();
    await connections.click();
    await add.click();
    await field.fill('editing-another-connection');
    const [post, list] = ['POST', 'GET'].map((method) =>
      page.waitForResponse(
        (r) => r.request().method() === method && new URL(r.url()).pathname === '/providers',
      ),
    );
    release();
    expect((await post).status()).toBe(202);
    expect((await (await list).json()).providers).toContainEqual(
      expect.objectContaining({ name: 'original-connection', status: 'pending' }),
    );
    await page.waitForLoadState('networkidle');
  } finally {
    release();
  }
  await expect(field).toHaveValue('editing-another-connection');
  await expect(page).toHaveURL(BASE_URL + '/connections');
  expect((await request.get(gateway.url + '/providers/editing-another-connection')).status()).toBe(
    404,
  );
  expect(created).toBe(1);
});

test('TC_023 - store and explicitly clear both test credential fields without attempting an account connection', async ({
  page,
  gateway,
  request,
}) => {
  const reads: string[] = [];
  page.on('request', (req) => {
    const { pathname } = new URL(req.url());
    if (
      pathname.endsWith('/start') ||
      pathname === '/transfers/inspect' ||
      pathname === '/transfers/review' ||
      (pathname === '/transfers' && req.method() === 'POST')
    )
      reads.push(pathname);
  });
  await page.goto(BASE_URL + '/connections/adapters');
  await grant(page, gateway.token);
  await page
    .locator('section')
    .filter({ has: page.getByRole('heading', { name: 'Binance Spot' }) })
    .getByRole('link', { name: 'Add provider' })
    .click();
  const form = page.getByRole('dialog', { name: 'Add provider' });
  const id = 'credential-fixture';
  await form.getByRole('textbox', { name: 'Provider name' }).fill(id);
  await form.getByLabel('API key', { exact: true }).fill('test-access');
  await form.getByLabel('API secret', { exact: true }).fill('test-material');
  await form.getByRole('button', { name: 'Review changes' }).click();
  const confirm = page.getByRole('dialog', { name: 'Create provider' });
  await expect(confirm).toContainText('New credentials will be stored');
  await expect(confirm).not.toContainText('test-material');
  const receipt = page.waitForResponse(
    (r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/providers',
  );
  await confirm.getByRole('button', { name: 'Create provider' }).click();
  expect((await receipt).status()).toBe(202);
  const inspect = async () => {
    const response = await request.get(gateway.url + '/providers/' + id, { maxRedirects: 0 });
    expect(response.status()).toBe(200);
    const reported = await response.json();
    expect(reported.settings).not.toHaveProperty('api_key');
    expect(reported.settings).not.toHaveProperty('api_secret');
    expect(reported.running).toBe(false);
    expect(reported.executionReady).toBe(false);
    return reported;
  };
  expect((await inspect()).credentialsConfigured).toBe(true);
  await expect(page.getByRole('heading', { name: id })).toBeVisible();
  await page.getByRole('button', { name: 'Edit settings' }).click();
  const edit = page.getByRole('dialog', { name: 'Edit provider' });
  await expect(edit.getByLabel('API key', { exact: true })).toHaveValue('');
  await expect(edit.getByLabel('API secret', { exact: true })).toHaveValue('');
  await edit
    .getByRole('checkbox', { name: 'Clear stored credentials before applying these settings' })
    .check();
  await edit.getByRole('button', { name: 'Review changes' }).click();
  const clear = page.getByRole('dialog', { name: 'Replace provider settings' });
  await expect(clear).toContainText('Existing credentials will be removed.');
  await clear.getByRole('button', { name: 'Save provider' }).click();
  await expect(edit).toBeHidden();
  expect((await inspect()).credentialsConfigured).toBe(false);
  expect(reads).toEqual([]);
});

test('TC_023 - follow private stream readiness and catalog generations without polling the full list of instruments', async ({
  page,
  gateway,
  request,
}) => {
  const source = await (await request.get(gateway.url + connection)).json();
  const first = '84d00be6-2740-448e-a646-0853e193dc62';
  const second = '71a32eb0-f137-4cbd-88f7-86f01f70ec09';
  const mode = { ready: false, starting: true, catalog: first, failed: false };
  let details = 0;
  const summaries: string[] = [];
  await page.clock.install();
  await page.route(
    (url) => url.pathname === '/providers' || url.pathname === connection,
    async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      const headers = { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin };
      const item = {
        ...source,
        running: !mode.starting,
        status: mode.starting ? 'starting' : 'running',
        credentialsConfigured: true,
        executionReady: mode.ready,
        instrumentRevision: mode.starting ? undefined : mode.catalog,
        instrumentCount: mode.starting ? 0 : 1,
      };
      if (new URL(route.request().url()).pathname === connection) {
        details++;
        const symbol = mode.catalog === first ? 'BTC-USDT' : 'ETH-USDT';
        return route.fulfill({
          headers,
          json: {
            ...item,
            instruments: mode.starting
              ? []
              : [source.instruments.find((i: { symbol: string }) => i.symbol === symbol)],
          },
        });
      }
      summaries.push(mode.catalog);
      if (mode.failed)
        return route.fulfill({
          status: 503,
          headers,
          json: { error: 'provider manager unavailable' },
        });
      return route.fulfill({
        headers,
        json: { providers: [{ ...item, instruments: undefined, adapter: source.identifier }] },
      });
    },
  );
  await page.goto(BASE_URL + detailPath);
  await expect(
    page.getByText('Startup requested. Checking the connection every two seconds.'),
  ).toBeVisible();
  await expect(page.getByText('Start this provider to load its instrument catalog.')).toHaveCount(
    0,
  );
  mode.starting = false;
  await page.clock.fastForward(2500);
  const waiting = page.getByText('Order stream: Not ready', { exact: true });
  const subscribed = page.getByText('Order stream: Private stream subscribed', { exact: true });
  const instruments = page.getByRole('listbox', { name: 'Instrument', exact: true });
  await expect(waiting).toBeVisible();
  await expect(instruments).toHaveValue('BTC-USDT');
  const warm = details;
  mode.ready = true;
  await page.clock.fastForward(10500);
  await expect(subscribed).toBeVisible();
  mode.ready = false;
  await page.clock.fastForward(10500);
  await expect(waiting).toBeVisible();
  await expect(subscribed).toHaveCount(0);
  expect(details).toBe(warm);
  mode.catalog = second;
  await page.clock.fastForward(10500);
  await expect(instruments).toHaveValue('ETH-USDT');
  expect(summaries).toContain(second);
  expect(details).toBe(warm + 1);
  mode.ready = true;
  await page.clock.fastForward(10500);
  await expect(subscribed).toBeVisible();
  mode.failed = true;
  await page.clock.fastForward(10500);
  await expect(page.getByText('Connection status not verified.', { exact: true })).toBeVisible();
  await expect(subscribed).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Edit settings' })).toBeDisabled();
  await expect(instruments).toHaveValue('ETH-USDT');
  mode.failed = false;
  await page.clock.fastForward(3000);
  await expect(subscribed).toBeVisible();
  await expect(page.getByRole('button', { name: 'Edit settings' })).toBeEnabled();
});

test('TC_023 - a provider outage cannot leave verified private-stream labels in the connection list', async ({
  page,
  gateway,
}) => {
  const name = 'fixture-account';
  await page.clock.install();
  let lost = false;
  await page.route(
    (url) => url.pathname === '/providers',
    async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      if (lost)
        return route.fulfill({
          status: 503,
          headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
          json: { error: 'provider manager unavailable' },
        });
      const response = await route.fetch({ url: gateway.url + '/providers', maxRedirects: 0 });
      const data = await response.json();
      const item = data.providers.find((p: { name: string }) => p.name === name);
      Object.assign(item, { running: true, status: 'running', executionReady: true });
      await route.fulfill({ response, json: data });
    },
  );
  await page.goto(BASE_URL + '/connections');
  const row = page.getByRole('row').filter({ has: page.getByRole('link', { name, exact: true }) });
  await expect(row).toContainText('Private stream subscribed');
  lost = true;
  await page.clock.fastForward(31000);
  await expect(row).toContainText('Unknown');
  await expect(row).not.toContainText('Private stream subscribed');
  await expect(row.getByRole('button', { name: 'Stop provider ' + name })).toBeDisabled();
});

test('TC_023 - later detail overrides an earlier ready stream, then a summary alone can restore it', async ({
  page,
  gateway,
  request,
}) => {
  const row = await (await request.get(gateway.url + connection)).json();
  const headers = { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin };
  let summaries = 0,
    detailReads = 0;
  const provider = { ...row, credentialsConfigured: true };
  await page.clock.install();
  await page.route(
    (url) => url.pathname === '/providers',
    async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      summaries++;
      await route.fulfill({
        headers,
        json: {
          providers: [
            {
              ...provider,
              adapter: provider.identifier,
              instruments: undefined,
              executionReady: true,
            },
          ],
        },
      });
    },
  );
  await page.route(
    (url) => url.pathname === connection,
    async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      detailReads++;
      await route.fulfill({ headers, json: { ...provider, executionReady: false } });
    },
  );
  await page.goto(BASE_URL + detailPath);
  await expect(page.getByText('Order stream: Not ready', { exact: true })).toBeVisible();
  await expect(
    page.getByText('Order stream: Private stream subscribed', { exact: true }),
  ).toHaveCount(0);
  expect(summaries).toBe(1);
  await page.clock.fastForward(11000);
  await expect(
    page.getByText('Order stream: Private stream subscribed', { exact: true }),
  ).toBeVisible();
  expect(summaries).toBe(2);
  expect(detailReads).toBe(1);
});

for (const area of ['risk', 'instances'] as const)
  test(
    'TC_023 - ' + area + ' editor follows a same-size catalog refresh without rewriting the draft',
    async ({ page, gateway, request }) => {
      const provider = await (await request.get(gateway.url + connection)).json();
      const headers = { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin };
      let newer = false,
        details = 0;
      await page.clock.install();
      await page.route(
        (url) => url.pathname === '/providers' || url.pathname === connection,
        async (route) => {
          if (route.request().method() !== 'GET') return route.fallback();
          const result = {
            ...provider,
            instrumentCount: 1,
            instrumentRevision: newer
              ? '6cc37f17-e5cb-402c-90ea-a139850b3732'
              : provider.instrumentRevision,
          };
          if (new URL(route.request().url()).pathname === connection) {
            details++;
            const symbol = newer ? 'ETH-USDT' : 'BTC-USDT';
            return route.fulfill({
              headers,
              json: {
                ...result,
                instruments: [
                  provider.instruments.find((i: { symbol: string }) => i.symbol === symbol),
                ],
              },
            });
          }
          await route.fulfill({
            headers,
            json: {
              providers: [{ ...result, instruments: undefined, adapter: provider.identifier }],
            },
          });
        },
      );
      await page.goto(BASE_URL + '/' + area);
      await grant(page, gateway.token);
      if (area === 'risk') {
        await page.getByRole('button', { name: 'Edit limits' }).click();
        const dialog = page.getByRole('dialog', { name: 'Edit risk limits' });
        await dialog.getByRole('button', { name: 'Add a cap' }).click();
        await dialog.getByRole('combobox', { name: 'Provider', exact: true }).fill('fixture-books');
        const symbol = dialog.getByRole('combobox', { name: 'Symbol', exact: true });
        await symbol.fill('BTC-USDT');
        await expect
          .poll(() => symbol.evaluate((el) => (el as HTMLInputElement).list?.options[0]?.value))
          .toBe('BTC-USDT');
        newer = true;
        await page.clock.fastForward(11000);
        await expect(
          dialog.getByText('Symbol is not in this connection’s current instrument list.'),
        ).toBeVisible();
        await expect(symbol).toHaveValue('BTC-USDT');
        await symbol.fill('ETH');
        await expect
          .poll(() => symbol.evaluate((el) => (el as HTMLInputElement).list?.options[0]?.value))
          .toBe('ETH-USDT');
      } else {
        await page.getByRole('button', { name: 'Create instance', exact: true }).click();
        const dialog = page.getByRole('dialog', { name: 'Create strategy instance' });
        await dialog.getByRole('checkbox', { name: /fixture-books/ }).check();
        const btc = dialog.getByRole('checkbox', { name: 'BTC-USDT' });
        await btc.check();
        newer = true;
        await page.clock.fastForward(11000);
        await expect(dialog.getByRole('checkbox', { name: 'ETH-USDT' })).toBeEnabled();
        await expect(btc).toHaveCount(0);
        await expect(dialog.getByRole('button', { name: 'Remove BTC-USDT' })).toBeEnabled();
      }
      expect(details).toBe(2);
    },
  );

test('TC_023 - a delayed catalog reply cannot revive an earlier private subscription', async ({
  page,
  gateway,
  request,
}) => {
  const row = await (await request.get(gateway.url + connection)).json();
  const headers = { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin };
  let summaries = 0,
    detailReads = 0;
  const provider = { ...row, credentialsConfigured: true };
  let release!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.clock.install();
  await page.route(
    (url) => url.pathname === '/providers',
    async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      summaries++;
      const current = {
        ...provider,
        adapter: provider.identifier,
        instruments: undefined,
        executionReady: summaries === 1,
      };
      await route.fulfill({
        headers,
        json: {
          providers: [
            current,
            {
              ...current,
              name: 'opening',
              executionReady: false,
              running: false,
              status: summaries === 1 ? 'starting' : 'stopped',
              instrumentCount: 0,
              instrumentRevision: undefined,
            },
          ],
        },
      });
    },
  );
  await page.route(
    (url) => url.pathname === connection,
    async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      detailReads++;
      await wait;
      await route.fulfill({ headers, json: { ...provider, executionReady: true } });
    },
  );
  try {
    await page.goto(BASE_URL + detailPath);
    await expect.poll(() => detailReads).toBe(1);
    const latest = page.waitForResponse(
      (r) => new URL(r.url()).pathname === '/providers' && r.request().method() === 'GET',
    );
    await page.clock.fastForward(2300);
    await (await latest).finished();
    expect(summaries).toBe(2);
    await page.clock.runFor(100);
  } finally {
    release();
  }
  await expect(page.getByRole('listbox', { name: 'Instrument', exact: true })).toBeVisible();
  await expect(page.getByText('Order stream: Not ready', { exact: true })).toBeVisible();
  await expect(
    page.getByText('Order stream: Private stream subscribed', { exact: true }),
  ).toHaveCount(0);
  expect(detailReads).toBe(1);
  expect(summaries).toBe(2);
});
