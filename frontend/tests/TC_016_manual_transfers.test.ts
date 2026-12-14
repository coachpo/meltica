import type { Page } from '@playwright/test';
import { test, expect, BASE_URL, grant, discard } from './test-helpers';

async function review(
  page: Page,
  token: string,
  asset: string,
  target: 'spot' | 'trading' = 'trading',
) {
  await page.goto(BASE_URL + '/transfers?provider=fixture-account');
  await expect(page.getByRole('heading', { name: 'Gateway access' })).toBeVisible();
  await grant(page, token);
  await page.getByRole('button', { name: 'Inspect account', exact: true }).click();
  await expect(page.getByText('Conditional', { exact: true })).toHaveCount(2);
  await page.getByRole('combobox', { name: 'Source wallet' }).selectOption('funding');
  await page.getByRole('combobox', { name: 'Destination wallet' }).selectOption(target);
  await page.getByRole('textbox', { name: 'Asset code' }).fill(asset);
  const amount = page.getByRole('textbox', { name: 'Amount', exact: true });
  await amount.fill('1e-8');
  await page.getByRole('button', { name: 'Check balance and review' }).click();
  await expect(amount).toHaveAttribute('aria-invalid', 'true');
  await amount.fill('2.500000000000000002');
  await page.getByRole('button', { name: 'Check balance and review' }).click();
  await expect(
    page.getByRole('main').getByText('insufficient available amount', { exact: true }),
  ).toBeVisible();
  await expect(amount).toHaveValue('2.500000000000000002');
  await amount.fill('2.000000000000000001');
  await page.getByRole('button', { name: 'Check balance and review' }).click();
  const dialog = page.getByRole('dialog', { name: 'Review internal transfer' });
  await expect(dialog.getByText('wallet-user')).toBeVisible();
  await expect(dialog.getByText(/Origin ID: [0-9a-f-]{36}/)).toBeVisible();
  await expect(dialog.getByText('2.000000000000000001 ' + asset)).toBeVisible();
  await expect(dialog.getByText('2.500000000000000001 ' + asset)).toBeVisible();
  await expect(
    dialog.getByText(
      target === 'trading' ? 'Funding wallet → Trading account' : 'Funding wallet → Spot wallet',
    ),
  ).toBeVisible();
  const confirm = dialog.getByRole('button', { name: 'Confirm transfer' });
  await expect(confirm).toBeDisabled();
  await dialog.getByRole('checkbox').check();
  await expect(confirm).toBeEnabled();
  return confirm;
}

test('TC_016 - manual transfer preserves precision, confirms only by lookup and clears private history on revocation', async ({
  page,
  gateway,
}) => {
  const requests: string[] = [];
  page.on('request', (req) => {
    const path = new URL(req.url()).pathname;
    if (path.startsWith('/transfers') && req.method() === 'POST') requests.push(path);
  });
  const confirm = await review(page, gateway.token, 'USDT');
  expect(requests).toEqual(['/transfers/inspect', '/transfers/review', '/transfers/review']);
  await confirm.click();
  const receipt = page.getByRole('dialog', { name: 'Transfer result' });
  await expect(receipt.getByText('Pending', { exact: true })).toBeVisible();
  await expect(receipt.getByText(/^fixture-[a-f0-9-]{36}$/)).toBeVisible();
  await expect(receipt.getByText('Succeeded', { exact: true })).not.toBeVisible();
  await receipt.getByRole('button', { name: 'Read local record' }).click();
  expect(requests.filter((x) => x.endsWith('/check'))).toHaveLength(0);
  await receipt.getByRole('button', { name: 'Check at exchange' }).click();
  await expect(receipt.getByText('Succeeded', { exact: true })).toBeVisible();
  await expect(receipt.getByRole('button', { name: 'Check at exchange' })).toHaveCount(0);
  expect(requests.filter((x) => x === '/transfers')).toHaveLength(1);
  expect(requests.filter((x) => x.endsWith('/check'))).toHaveLength(1);
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: '简体中文' }).click();
  await expect(page.getByRole('heading', { name: '划转台账' })).toBeVisible();
  const settledAmount = page.getByText('2.000000000000000001 USDT', { exact: true });
  await expect(settledAmount).toBeVisible();
  // A ledger at the end of the document must not disappear several
  // screens below the operator when rows reflow into narrower panels.
  await settledAmount.evaluate((el) => el.scrollIntoView({ block: 'center' }));
  await expect(settledAmount).toBeInViewport({ ratio: 1 });
  for (const [width, height] of [
    [768, 1024],
    [390, 844],
  ]) {
    await page.setViewportSize({ width, height });
    await expect(settledAmount).toBeInViewport({ ratio: 1 });
  }
  expect(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))).not.toMatch(
    /proof|2\.000000000000000001|wallet-user/,
  );
  await page.route(
    (url) => url.pathname === '/transfers' && url.searchParams.has('offset'),
    (route) =>
      route.fulfill({
        status: 401,
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: { error: 'missing or invalid bearer token' },
      }),
  );
  const rejected = page.waitForResponse(
    (r) => r.status() === 401 && new URL(r.url()).pathname === '/transfers',
  );
  await page.getByRole('button', { name: '刷新本地台账' }).click();
  await rejected;
  await expect(page.getByText('2.000000000000000001 USDT', { exact: true })).toHaveCount(0);
  await expect(page.getByRole('heading', { name: '划转台账' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: '打开访问授权' })).toBeVisible();
});

test('TC_016 - lost submission reply recovers by original request and never posts twice', async ({
  page,
  gateway,
}) => {
  const confirm = await review(page, gateway.token, 'ETH');
  let count = 0;
  await page.route('**/transfers', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    count++;
    const sent = await route.fetch({ url: gateway.url + '/transfers', maxRedirects: 0 });
    expect(sent.status()).toBe(200);
    await route.abort('failed');
  });
  await confirm.click();
  const receipt = page.getByRole('dialog', { name: 'Transfer result' });
  await expect(receipt.getByText('Pending', { exact: true })).toBeVisible();
  await expect(receipt.getByText('2.000000000000000001 ETH', { exact: true })).toBeVisible();
  await receipt.getByRole('button', { name: 'Check at exchange' }).click();
  await expect(receipt.getByText('Succeeded', { exact: true })).toBeVisible();
  await page.keyboard.press('Escape');
  await page.reload();
  await grant(page, gateway.token);
  const journal = page.getByRole('table', { name: 'Transfer journal' });
  await expect(journal.getByText('2.000000000000000001 ETH')).toBeVisible();
  expect(count).toBe(1);
});

test('TC_016 - an expired confirmation cannot be dispatched from an old tab', async ({
  page,
  gateway,
}) => {
  const confirm = await review(page, gateway.token, 'BTC');
  await page.clock.install();
  await page.clock.fastForward(125000);
  await expect(confirm).toBeDisabled();
  await expect(page.getByText(/Review expired or account changed/)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('textbox', { name: 'Amount', exact: true })).toHaveValue(
    '2.000000000000000001',
  );
});

test('TC_016 - changed owner between preview and confirmation rejects the old approval', async ({
  page,
  gateway,
  request,
}) => {
  const confirm = await review(page, gateway.token, 'USDC');
  const path = '/strategy/instances/wallet-user';
  const before = await (await request.get(gateway.url + path)).json();
  const { revision } = await (await request.get(gateway.url + '/control/revision')).json();
  const result = await request.put(gateway.url + path, {
    headers: { Authorization: 'Bearer ' + gateway.token, 'X-Meltica-Revision': revision },
    maxRedirects: 0,
    data: {
      id: 'wallet-user',
      strategy: before.strategy,
      scope: {
        'fixture-account': {
          symbols: [
            before.scope['fixture-account'].symbols[0] === 'BTC-USDT' ? 'ETH-USDT' : 'BTC-USDT',
          ],
        },
      },
    },
  });
  expect(result.status()).toBe(200);
  expect((await result.json()).originId).not.toBe(before.originId);
  const denied = page.waitForResponse(
    (r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/transfers',
  );
  await confirm.click();
  expect((await denied).status()).toBe(409);
  const receipt = page.getByRole('dialog', { name: 'Transfer result' });
  await expect(receipt.getByText('No verified result')).toBeVisible();
  await expect(receipt.getByText('review expired or account changed')).toBeVisible();
  await expect(receipt.getByText('transfer record not found')).toBeVisible();
  await expect(receipt.getByRole('button', { name: 'Confirm transfer' })).toHaveCount(0);
});

test('TC_016 - reopening an unsaved exchange receipt retains its ID without issuing a second transfer', async ({
  page,
  gateway,
}) => {
  const id = '68b5caa8-2229-425e-9886-06f5946ad686';
  const venueId = '971953598500000001';
  const headers = { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin };
  // Use one internally consistent Binance snapshot for the entire browser flow.
  const profile = {
    venue: 'binance',
    mode: 'separate',
    provider: 'fixture-account',
    account: '••••8123 / test',
    dependents: [
      {
        provider: 'fixture-account',
        id: 'wallet-user',
        originId: 'e20a2c90-aa3c-431c-bbe4-4a81f5152822',
        running: false,
        dryRun: true,
      },
    ],
  };
  await page.route('**/transfers/inspect', (route) =>
    route.fulfill({
      json: {
        ...profile,
        spotPermission: 'conditional',
        transferPermission: 'conditional',
        routes: [{ from: 'funding', to: 'spot' }],
        wallets: ['funding', 'spot'],
      },
      headers,
    }),
  );
  await page.route('**/transfers/review', (route) => {
    const intent = route.request().postDataJSON();
    if (intent.amount === '2.500000000000000002')
      return route.fulfill({
        status: 409,
        json: { error: 'insufficient available amount' },
        headers,
      });
    const checked = Date.now();
    return route.fulfill({
      json: {
        ...profile,
        ...intent,
        id,
        checked,
        expires: checked + 120000,
        available: '2.500000000000000001',
        basis: 'free',
        proof: 'a'.repeat(64),
      },
      headers,
    });
  });
  const confirm = await review(page, gateway.token, 'USDT', 'spot');
  let posts = 0;
  let stored: Record<string, unknown> | undefined;
  // Simulate an exchange receipt reaching the tab while the local save fails.
  // Never send this synthetic transfer to the gateway.
  await page.route(
    (url) => url.pathname === '/transfers' || url.pathname === '/transfers/' + id,
    async (route) => {
      const req = route.request();
      if (req.method() === 'POST') {
        posts++;
        const review = req.postDataJSON().review;
        delete review.proof;
        stored = {
          ...review,
          state: 'unknown',
          code: 'dispatch_unconfirmed',
          journalVersion: '2',
          requested: review.checked,
          updated: review.checked,
        };
        return route.fulfill({
          json: { ...stored, venueId, code: 'result_not_persisted' },
          headers,
        });
      }
      if (!stored || req.method() !== 'GET') return route.fallback();
      const json =
        new URL(req.url()).pathname === '/transfers'
          ? { offset: 0, more: false, transfers: [stored] }
          : stored;
      return route.fulfill({ json, headers });
    },
  );
  await confirm.click();
  const receipt = page.getByRole('dialog', { name: 'Transfer result' });
  await expect(receipt.getByText('Receipt not saved')).toBeVisible();
  await expect(receipt.getByText(venueId)).toBeVisible();
  await page.keyboard.press('Escape');
  await page
    .getByRole('table', { name: 'Transfer journal' })
    .getByRole('button', { name: id })
    .click();
  await expect(receipt.getByText(venueId)).toBeVisible();
  await expect(receipt.getByRole('button', { name: 'Check at exchange' })).toHaveCount(0);
  await page.keyboard.press('Escape');
  await page.getByRole('textbox', { name: 'Find by request ID' }).fill(id);
  await page.getByRole('button', { name: 'Read local record' }).click();
  await expect(receipt.getByText(venueId)).toBeVisible();
  await expect(receipt.getByText('Receipt not saved')).toBeVisible();
  await expect(receipt.getByRole('button', { name: 'Check at exchange' })).toHaveCount(0);
  expect(posts).toBe(1);
});

test('TC_016 - changing the connection shows its unresolved transfer without a signed lookup', async ({
  page,
  gateway,
  request,
}) => {
  const send = await review(page, gateway.token, 'USDT');
  await send.click();
  const result = page.getByRole('dialog', { name: 'Transfer result' });
  const venueId = await result.getByText(/^fixture-[a-f0-9-]{36}$/).innerText();
  const requestId = venueId.slice('fixture-'.length);
  await page.keyboard.press('Escape');
  let release!: () => void;
  const pause = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route(
    (url) =>
      url.pathname === '/transfers/impact' &&
      url.searchParams.get('provider') === 'fixture-account',
    async (route) => {
      await pause;
      await route.fallback();
    },
  );
  const writes: string[] = [];
  page.on('request', (req) => {
    const path = new URL(req.url()).pathname;
    if (path.startsWith('/transfers') && req.method() !== 'GET') writes.push(path);
  });
  await page.getByRole('link', { name: 'Connections', exact: true }).click();
  await page.getByRole('link', { name: 'fixture-account', exact: true }).click();
  await page.getByRole('button', { name: 'Edit settings' }).click();
  const edit = page.getByRole('dialog', { name: 'Edit provider' });
  await edit
    .getByRole('checkbox', { name: 'Clear stored credentials before applying these settings' })
    .check();
  await edit.getByRole('button', { name: 'Review changes' }).click();
  const decision = page.getByRole('dialog', { name: 'Replace provider settings' });
  try {
    await expect(decision).toContainText('Reading the local transfer journal');
    await expect(decision.getByRole('button', { name: 'Save provider' })).toBeDisabled();
  } finally {
    release();
  }
  await expect(decision.getByText('Unresolved transfer', { exact: true })).toBeVisible();
  await expect(decision.getByRole('button', { name: 'Save provider' })).toBeEnabled();
  await expect(decision.getByText(requestId, { exact: true })).toBeVisible();
  await expect(decision).toContainText('original connection name and account');
  await decision.getByRole('button', { name: 'Cancel' }).click();
  await expect(edit).toBeVisible();
  await edit.getByRole('button', { name: 'Cancel' }).click();
  await discard(page);
  await page.getByRole('link', { name: 'Backup & restore', exact: true }).click();
  const backup = await (await request.get(gateway.url + '/context/backup')).json();
  await page.getByLabel('Import JSON file').setInputFiles({
    name: 'retire.json',
    mimeType: 'application/json',
    buffer: Buffer.from(JSON.stringify({ ...backup, providers: [], lambdas: [] })),
  });
  await expect(page.getByText('Loaded retire.json')).toBeVisible();
  await page.getByRole('button', { name: 'Validate backup' }).click();
  const replace = page.getByRole('dialog', { name: 'Review context replacement' });
  await expect(replace.getByText(requestId, { exact: true })).toBeVisible();
  await replace.getByRole('button', { name: 'Review restore' }).click();
  const confirmation = page.getByRole('dialog', { name: 'Replace gateway context' });
  await expect(confirmation.getByText(requestId, { exact: true })).toBeVisible();
  await confirmation.getByRole('button', { name: 'Cancel' }).click();
  // Another operator completes the fixture lookup without changing
  // providers, instance definitions or the gateway configuration revision.
  const resolved = await request.post(gateway.url + '/transfers/' + requestId + '/check', {
    headers: { Authorization: 'Bearer ' + gateway.token },
    data: { scope: 'exchange' },
    maxRedirects: 0,
  });
  expect((await resolved.json()).state).toBe('succeeded');
  const reload = page.waitForResponse(
    (r) =>
      new URL(r.url()).pathname === '/transfers/impact' &&
      new URL(r.url()).searchParams.getAll('provider').includes('fixture-account') &&
      r.request().method() === 'GET' &&
      r.status() === 200,
  );
  await replace.getByRole('button', { name: 'Refresh comparison' }).click();
  await reload;
  await expect(replace.getByRole('button', { name: 'Review restore' })).toBeEnabled();
  await expect(replace.getByText(requestId, { exact: true })).toHaveCount(0);
  expect(writes).toEqual([]);
});

test('TC_016 - resolve a failed verification without replaying the obsolete failure after success', async ({
  page,
  gateway,
}) => {
  const confirm = await review(page, gateway.token, 'USDT');
  await confirm.click();
  const receipt = page.getByRole('dialog', { name: 'Transfer result' });
  const check = receipt.getByRole('button', { name: 'Check at exchange' });
  await expect(check).toBeEnabled();
  let calls = 0;
  await page.route(
    (url) => url.pathname.startsWith('/transfers/') && url.pathname.endsWith('/check'),
    async (route) => {
      if (route.request().method() !== 'POST' || ++calls > 1) return route.fallback();
      return route.fulfill({
        status: 503,
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: { error: 'lookup temporarily unavailable' },
      });
    },
  );
  await check.click();
  await expect(receipt.getByRole('alert')).toContainText('lookup temporarily unavailable');
  await expect(check).toBeEnabled();
  await check.click();
  await expect(receipt.getByText('Succeeded', { exact: true })).toBeVisible();
  expect(calls).toBe(2);
  await expect(receipt.getByRole('alert')).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(receipt).toBeHidden();
  expect(await page.getByText('Transfer not confirmed', { exact: true }).count()).toBe(0);
  await expect(page.getByText('lookup temporarily unavailable', { exact: true })).toHaveCount(0);
  await expect(
    page.getByRole('table', { name: 'Transfer journal' }).getByText('Succeeded', { exact: true }),
  ).toBeVisible();
});

test('TC_016 - ignore an inspection response after switching the selected provider', async ({
  page,
  gateway,
}) => {
  await page.goto(BASE_URL + '/transfers?provider=fixture-account');
  await grant(page, gateway.token);
  let release!: () => void;
  const wait = new Promise<void>((r) => {
    release = r;
  });
  const path = '/transfers/inspect';
  await page.route(
    (url) => url.pathname === path,
    async (route) => {
      if (route.request().method() !== 'POST') return route.fallback();
      const inspected = await route.fetch({ url: gateway.url + path, maxRedirects: 0 });
      await wait;
      await route.fulfill({ response: inspected });
    },
  );
  const held = page.waitForRequest(
    (r) => r.method() === 'POST' && new URL(r.url()).pathname === path,
  );
  const completed = page.waitForResponse(
    (r) => r.request().method() === 'POST' && new URL(r.url()).pathname === path,
  );
  await page.getByRole('button', { name: 'Inspect account', exact: true }).click();
  await held;
  const select = page.getByRole('combobox', { name: 'Provider', exact: true });
  await select.selectOption('fixture-books');
  await expect(select).toHaveValue('fixture-books');
  release();
  const response = await completed;
  expect(response.status()).toBe(200);
  await response.finished();
  await page.evaluate(
    () =>
      new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      ),
  );
  expect(await page.getByText('Account inspected', { exact: true }).count()).toBe(0);
  await expect(page.getByRole('heading', { name: 'Inspected account' })).toHaveCount(0);
  await expect(select).toHaveValue('fixture-books');
});

test('TC_016 - an unverified lifecycle change suspends a transfer review without instructing another private read', async ({
  page,
  gateway,
}) => {
  await page.clock.install();
  const submit = await review(page, gateway.token, 'USDT');
  const dialog = page.getByRole('dialog', { name: 'Review internal transfer' });
  const posts: string[] = [];
  page.on('request', (req) => {
    const path = new URL(req.url()).pathname;
    if (req.method() === 'POST' && path.startsWith('/transfers')) posts.push(path);
  });
  let held = true;
  await page.route('**/control/revision', (route) =>
    !held
      ? route.fallback()
      : route.fulfill({
          status: 200,
          headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
          json: {
            revision: 'pending',
            contextState: 'change_unverified',
            uncertainInstances: ['prior-orders'],
          },
        }),
  );
  await page.clock.fastForward(16000);
  await expect(submit).toBeDisabled();
  await expect(dialog.getByRole('alert')).toContainText(
    'Configuration changes and transfers are paused.',
  );
  await expect(dialog).not.toContainText('inspect the account again');
  held = false;
  await page.clock.fastForward(16000);
  await expect(dialog.getByRole('alert')).toContainText('This review is no longer valid.');
  await expect(submit).toBeDisabled();
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(page.getByRole('heading', { name: 'Transfer journal' })).toBeVisible();
  expect(posts).toEqual([]);
});

test('TC_016 - another instruction under the same ID cannot confirm or check the reviewed transfer', async ({
  page,
  gateway,
}) => {
  const confirm = await review(page, gateway.token, 'ETH');
  const headers = { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin };
  let stored: Record<string, unknown> | undefined;
  let posts = 0,
    checks = 0;
  await page.route(
    (url) => url.pathname.startsWith('/transfers'),
    async (route) => {
      const req = route.request(),
        path = new URL(req.url()).pathname;
      if (req.method() === 'POST' && path === '/transfers') {
        posts++;
        const row = req.postDataJSON().review;
        delete row.proof;
        stored = {
          ...row,
          amount: '1',
          requested: row.checked,
          updated: row.checked,
          state: 'succeeded',
          venueId: 'foreign-17',
          journalVersion: '4',
        };
        return route.fulfill({
          headers,
          status: 409,
          json: { error: 'transfer request ID already bound to different terms' },
        });
      }
      if (req.method() === 'POST' && path.endsWith('/check')) {
        checks++;
        return route.abort('failed');
      }
      if (
        stored &&
        req.method() === 'GET' &&
        (path === '/transfers/' + stored.id || path === '/transfers')
      )
        return route.fulfill({
          headers,
          json: path === '/transfers' ? { offset: 0, more: false, transfers: [stored] } : stored,
        });
      return route.fallback();
    },
  );
  await confirm.click();
  const result = page.getByRole('dialog', { name: 'Transfer result' });
  await expect(result.getByText('Conflicting transfer details', { exact: true })).toBeVisible();
  await expect(result.getByText('2.000000000000000001 ETH', { exact: true })).toBeVisible();
  await expect(result).not.toContainText('foreign-17');
  await expect(result.getByText('Succeeded', { exact: true })).toHaveCount(0);
  await expect(result.getByRole('button', { name: 'Check at exchange' })).toHaveCount(0);
  await page.keyboard.press('Escape');
  const list = page.getByRole('table', { name: 'Transfer journal' });
  await expect(list.getByText('Succeeded', { exact: true })).toHaveCount(0);
  await expect(list.getByText('1 ETH', { exact: true })).toHaveCount(0);
  await expect(list.getByText('Original terms', { exact: true })).toBeVisible();
  await expect(list.getByText('2.000000000000000001 ETH', { exact: true })).toBeVisible();
  await list.getByRole('button', { name: String(stored!.id) }).click();
  await expect(result).toContainText('Conflicting transfer details');
  await expect(result).not.toContainText('foreign-17');
  expect([posts, checks]).toEqual([1, 0]);
});

test('TC_016 - an older local read cannot undo a verified terminal result even in the same millisecond', async ({
  page,
  gateway,
}) => {
  const confirm = await review(page, gateway.token, 'USDT');
  const headers = { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin };
  let saved: Record<string, unknown> | undefined;
  let stale = false,
    unavailable = false,
    posts = 0,
    checks = 0;
  await page.route(
    (url) => url.pathname.startsWith('/transfers'),
    async (route) => {
      const req = route.request(),
        path = new URL(req.url()).pathname;
      if (req.method() === 'POST' && path === '/transfers') {
        posts++;
        const response = await route.fetch({ url: gateway.url + path, maxRedirects: 0 });
        saved = await response.json();
        return route.fulfill({ response });
      }
      if (req.method() === 'POST' && path.endsWith('/check')) {
        checks++;
        const response = await route.fetch({ url: gateway.url + path, maxRedirects: 0 });
        const terminal = await response.json();
        expect(terminal.state).toBe('succeeded');
        stale = true;
        return route.fulfill({ response, json: { ...terminal, updated: saved!.updated } });
      }
      if (
        saved &&
        stale &&
        req.method() === 'GET' &&
        (path === '/transfers/' + saved.id || path === '/transfers')
      ) {
        if (unavailable && path !== '/transfers')
          return route.fulfill({
            status: 503,
            headers,
            json: { error: 'transfer journal unavailable' },
          });
        return route.fulfill({
          headers,
          json: path === '/transfers' ? { offset: 0, more: false, transfers: [saved] } : saved,
        });
      }
      return route.fallback();
    },
  );
  await confirm.click();
  const result = page.getByRole('dialog', { name: 'Transfer result' });
  const check = result.getByRole('button', { name: 'Check at exchange' });
  await expect(check).toBeEnabled();
  await check.click();
  await expect(result.getByText('Succeeded', { exact: true })).toBeVisible();
  await page.keyboard.press('Escape');
  const list = page.getByRole('table', { name: 'Transfer journal' });
  await expect(list.getByText('Succeeded', { exact: true })).toBeVisible();
  await list.getByRole('button', { name: String(saved!.id) }).click();
  await expect(result.getByText('Succeeded', { exact: true })).toBeVisible();
  await expect(result).toContainText('An older journal response was received.');
  await expect(check).toHaveCount(0);
  await page.keyboard.press('Escape');
  unavailable = true;
  await page.getByRole('button', { name: 'View result', exact: true }).click();
  await expect(result).toContainText('transfer journal unavailable');
  await expect(result.getByText('Succeeded', { exact: true })).toBeVisible();
  await expect(check).toHaveCount(0);
  expect([posts, checks]).toEqual([1, 1]);
});

test('TC_016 - two unanswered submissions keep both original IDs across navigation in this tab', async ({
  page,
  gateway,
}) => {
  const first = await review(page, gateway.token, 'ETH');
  const ids: string[] = [];
  await page.route(
    (url) => url.pathname === '/transfers',
    async (route) => {
      if (route.request().method() !== 'POST') return route.fallback();
      ids.push(route.request().postDataJSON().review.id);
      return route.abort('failed');
    },
  );
  const result = page.getByRole('dialog', { name: 'Transfer result' });
  await first.click();
  await expect(result).toContainText('No verified result');
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: 'Inspect account', exact: true }).click();
  await page.getByRole('combobox', { name: 'Source wallet' }).selectOption('funding');
  await page.getByRole('combobox', { name: 'Destination wallet' }).selectOption('trading');
  await page.getByRole('textbox', { name: 'Asset code' }).fill('USDT');
  await page.getByRole('textbox', { name: 'Amount', exact: true }).fill('0.01');
  await page.getByRole('button', { name: 'Check balance and review' }).click();
  const next = page.getByRole('dialog', { name: 'Review internal transfer' });
  await next.getByRole('checkbox').check();
  await next.getByRole('button', { name: 'Confirm transfer' }).click();
  await expect(result).toContainText('No verified result');
  await page.keyboard.press('Escape');
  await page.getByRole('link', { name: 'Connections', exact: true }).click();
  await page.getByRole('link', { name: 'Transfers', exact: true }).click();
  expect(ids).toHaveLength(2);
  expect(ids[0]).not.toBe(ids[1]);
  await expect(page.getByText(ids[1], { exact: true })).toBeVisible();
  const prior = page.getByRole('button', { name: 'Review request ' + ids[0] });
  await prior.click();
  await expect(result).toContainText('No verified result');
  await expect(result).toContainText(ids[0]);
  await expect(result.getByText('2.000000000000000001 ETH', { exact: true })).toBeVisible();
  await expect(result).not.toContainText(ids[1]);
  await expect(result.getByRole('button', { name: 'Check at exchange' })).toHaveCount(0);
  expect(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))).not.toMatch(
    /proof|2\.000000000000000001|wallet-user/,
  );
  expect(ids).toHaveLength(2);
});

test('TC_016 - a conflicting list read blocks signed verification from every entry until a matching detail is read', async ({
  page,
  gateway,
}) => {
  const confirm = await review(page, gateway.token, 'ETH');
  let pending: Record<string, unknown> | undefined;
  let broken = true,
    submits = 0,
    checks = 0;
  const headers = { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin };
  await page.route(
    (url) => url.pathname.startsWith('/transfers'),
    async (route) => {
      const req = route.request(),
        path = new URL(req.url()).pathname;
      if (req.method() === 'POST' && path === '/transfers') {
        submits++;
        const response = await route.fetch({ url: gateway.url + path, maxRedirects: 0 });
        pending = await response.json();
        return route.fulfill({ response });
      }
      if (req.method() === 'POST' && path.endsWith('/check')) {
        checks++;
        return route.abort('failed');
      }
      if (!pending || req.method() !== 'GET') return route.fallback();
      if (path === '/transfers' && broken)
        return route.fulfill({
          headers,
          json: { offset: 0, more: false, transfers: [{ ...pending, amount: '1' }] },
        });
      if (path === '/transfers/' + pending.id && broken)
        return route.fulfill({
          status: 503,
          headers,
          json: { error: 'transfer journal unavailable' },
        });
      return route.fallback();
    },
  );
  await confirm.click();
  const result = page.getByRole('dialog', { name: 'Transfer result' });
  await expect(result).toContainText('transfer journal unavailable');
  await page.keyboard.press('Escape');
  const list = page.getByRole('table', { name: 'Transfer journal' });
  await expect(list).toContainText('Conflicting transfer details');
  await expect(list.getByText('1 ETH', { exact: true })).toHaveCount(0);
  await expect(list.getByText('2.000000000000000001 ETH', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'View result', exact: true }).click();
  await expect(result).toContainText('transfer journal unavailable');
  await expect(result).toContainText('Conflicting transfer details');
  await expect(result).toContainText('2.000000000000000001 ETH');
  const lookup = result.getByRole('button', { name: 'Check at exchange' });
  await expect(lookup).toHaveCount(0);
  broken = false;
  await result.getByRole('button', { name: 'Read local record' }).click();
  await expect(lookup).toBeEnabled();
  await expect(result).not.toContainText('Conflicting transfer details');
  await page.keyboard.press('Escape');
  await expect(list).not.toContainText('Conflicting transfer details');
  await expect(list.getByText('Pending', { exact: true })).toBeVisible();
  await expect(list.getByText('2.000000000000000001 ETH', { exact: true })).toBeVisible();
  expect([submits, checks]).toEqual([1, 0]);
});

test('TC_016 - keep high-precision amounts readable and make the journal filter explicit when switching connections', async ({
  page,
  gateway,
}) => {
  const send = await review(page, gateway.token, 'USDT');
  await send.click();
  const result = page.getByRole('dialog', { name: 'Transfer result' });
  await expect(result.getByText('Pending', { exact: true })).toBeVisible();
  await page.keyboard.press('Escape');
  const writes: string[] = [];
  page.on('request', (req) => {
    if (req.method() === 'POST') writes.push(new URL(req.url()).pathname);
  });
  const journal = page.getByRole('table', { name: 'Transfer journal' });
  const amount = journal.getByText('2.000000000000000001 USDT', { exact: true });
  await expect(amount).toBeVisible();
  for (const width of [1440, 1024, 820, 768, 390]) {
    await page.setViewportSize({ width, height: 900 });
    const lines = await amount.evaluate((el) => {
      const node = document.createTreeWalker(el, NodeFilter.SHOW_TEXT).nextNode()!;
      const range = document.createRange();
      range.setStart(node, 0);
      range.setEnd(node, '2.000000000000000001'.length);
      return new Set([...range.getClientRects()].filter((r) => r.width > 0).map((r) => r.top)).size;
    });
    expect(lines, 'numeric lines at ' + width).toBe(1);
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth - innerWidth),
    ).toBeLessThanOrEqual(0);
  }
  const filter = page.getByRole('searchbox', { name: 'Provider, account, asset or ID' });
  await page.getByRole('button', { name: 'Filter to fixture-account' }).press('Enter');
  await expect(filter).toBeFocused();
  await expect(amount).toBeVisible();
  await page.getByRole('combobox', { name: 'Provider', exact: true }).selectOption('fixture-books');
  await expect(
    page.getByText('Journal connection: fixture-account', { exact: true }),
  ).toBeVisible();
  await page.getByRole('button', { name: 'Filter to fixture-books' }).press('Enter');
  await expect(page.getByText('No matching transfers.')).toBeVisible();
  await expect(page.getByText('Journal connection: fixture-books', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Clear filters' }).press('Enter');
  await expect(filter).toBeFocused();
  await expect(amount).toBeVisible();
  await expect(page.getByText('Journal connection: fixture-books', { exact: true })).toHaveCount(0);
  expect(writes).toEqual([]);
});

test('TC_016 - reading a settled transfer locally moves it out of an unresolved journal filter', async ({
  page,
  gateway,
  request,
}) => {
  const send = await review(page, gateway.token, 'ETH');
  await send.click();
  const result = page.getByRole('dialog', { name: 'Transfer result' });
  const venueId = await result.getByText(/^fixture-[a-f0-9-]{36}$/).innerText();
  const id = venueId.slice('fixture-'.length);
  await page.keyboard.press('Escape');
  const writes: string[] = [];
  page.on('request', (req) => {
    if (req.method() === 'POST') writes.push(new URL(req.url()).pathname);
  });
  const selection = page.getByRole('combobox', { name: 'State', exact: true });
  await selection.selectOption('unresolved');
  const journal = page.getByRole('table', { name: 'Transfer journal' });
  const trigger = journal.getByRole('button', { name: id, exact: true });
  await expect(journal.getByText('Pending', { exact: true })).toBeVisible();
  const settled = await request.post(gateway.url + '/transfers/' + id + '/check', {
    headers: { Authorization: 'Bearer ' + gateway.token },
    maxRedirects: 0,
    data: { scope: 'exchange' },
  });
  expect((await settled.json()).state).toBe('succeeded');
  await trigger.press('Enter');
  await expect(result.getByText('Succeeded', { exact: true })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(selection).toHaveValue('unresolved');
  await expect(page.getByText('No matching transfers.')).toBeVisible();
  await expect(trigger).toHaveCount(0);
  await selection.selectOption('succeeded');
  await expect(trigger).toBeVisible();
  await expect(journal.getByText('Succeeded', { exact: true })).toBeVisible();
  expect(writes).toEqual([]);
});

for (const state of ['unresolved', 'succeeded'] as const) {
  test(
    'TC_016 - ignore an earlier first page of ' +
      state +
      ' transfers when a local detail changes membership',
    async ({ page, gateway, request }) => {
      const send = await review(page, gateway.token, 'ETH');
      await send.click();
      const result = page.getByRole('dialog', { name: 'Transfer result' });
      const venueId = await result.getByText(/^fixture-[a-f0-9-]{36}$/).innerText();
      const id = venueId.slice('fixture-'.length);
      await page.keyboard.press('Escape');
      let release!: () => void;
      const wait = new Promise<void>((resolve) => {
        release = resolve;
      });
      let held = false,
        reads = 0,
        posts = 0;
      page.on('request', (req) => {
        if (req.method() === 'POST') posts++;
      });
      await page.route(
        (url) => url.pathname === '/transfers' && url.searchParams.get('state') === state,
        async (route) => {
          if (route.request().method() !== 'GET' || ++reads !== 1) return route.fallback();
          const url = new URL(route.request().url());
          const response = await route.fetch({
            url: gateway.url + url.pathname + url.search,
            maxRedirects: 0,
          });
          expect((await response.json()).transfers.length).toBe(state === 'unresolved' ? 1 : 0);
          held = true;
          await wait;
          await route.fulfill({ response });
        },
      );
      try {
        await page.getByRole('combobox', { name: 'State', exact: true }).selectOption(state);
        await expect.poll(() => held).toBe(true);
        const other = await request.post(gateway.url + '/transfers/' + id + '/check', {
          headers: { authorization: 'Bearer ' + gateway.token },
          maxRedirects: 0,
          data: { scope: 'exchange' },
        });
        expect((await other.json()).state).toBe('succeeded');
        await page.getByRole('button', { name: 'View result', exact: true }).click();
        await expect(result.getByText('Succeeded', { exact: true })).toBeVisible();
      } finally {
        release();
      }
      await page.keyboard.press('Escape');
      await expect.poll(() => reads).toBeGreaterThan(1);
      const journal = page.getByRole('table', { name: 'Transfer journal' });
      if (state === 'unresolved') {
        await expect(page.getByText('No matching transfers.')).toBeVisible();
        await expect(journal).toHaveCount(0);
      } else {
        await expect(journal.getByText('Succeeded', { exact: true })).toBeVisible();
        await expect(journal.getByRole('button', { name: id })).toBeVisible();
      }
      expect(posts).toBe(0);
    },
  );
}

test('TC_016 - manually entering a visible ID preserves its terms and separates a stale filtered page from a settled receipt', async ({
  page,
  gateway,
  request,
}) => {
  const send = await review(page, gateway.token, 'ETH');
  await send.click();
  const result = page.getByRole('dialog', { name: 'Transfer result' });
  const id = (await result.getByText(/^fixture-[a-f0-9-]{36}$/).innerText()).slice(
    'fixture-'.length,
  );
  await page.keyboard.press('Escape');
  await page.reload();
  await grant(page, gateway.token);
  const journal = page.getByRole('table', { name: 'Transfer journal' });
  const filter = page.getByRole('combobox', { name: 'State', exact: true });
  const first = page.waitForResponse(
    (r) =>
      r.request().method() === 'GET' && new URL(r.url()).searchParams.get('state') === 'unresolved',
  );
  await filter.selectOption('unresolved');
  await first;
  await expect(journal.getByText('2.000000000000000001 ETH', { exact: true })).toBeVisible();
  let wrong = true,
    offline = false,
    posts = 0;
  page.on('request', (r) => {
    if (r.method() === 'POST') posts++;
  });
  const path = '/transfers/' + id;
  await page.route(
    (url) => url.pathname === path,
    async (route) => {
      if (!wrong || route.request().method() !== 'GET') return route.fallback();
      const response = await route.fetch({ url: gateway.url + path, maxRedirects: 0 });
      await route.fulfill({ response, json: { ...(await response.json()), amount: '1' } });
    },
  );
  await page.route(
    (url) => url.pathname === '/transfers' && url.searchParams.get('state') === 'unresolved',
    (route) => {
      if (!offline || route.request().method() !== 'GET') return route.fallback();
      return route.fulfill({
        status: 503,
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: { error: 'transfer journal unavailable' },
      });
    },
  );
  await page.getByRole('textbox', { name: 'Find by request ID' }).fill(id);
  await page.getByRole('button', { name: 'Read local record' }).click();
  await expect(result).toContainText('Conflicting transfer details');
  await expect(result.getByText('2.000000000000000001 ETH', { exact: true })).toBeVisible();
  await expect(result.getByRole('button', { name: 'Check at exchange' })).toHaveCount(0);
  const other = await request.post(gateway.url + path + '/check', {
    headers: { authorization: 'Bearer ' + gateway.token },
    maxRedirects: 0,
    data: { scope: 'exchange' },
  });
  expect((await other.json()).state).toBe('succeeded');
  wrong = false;
  offline = true;
  await result.getByRole('button', { name: 'Read local record' }).click();
  await expect(result.getByText('Succeeded', { exact: true })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(
    page.getByText('Transfer journal update failed. Showing the last response.'),
  ).toBeVisible();
  await expect(page.getByText('No matching transfers.')).toHaveCount(0);
  await expect(journal).toHaveCount(0);
  const moved = page.getByRole('status').filter({ hasText: 'No longer in this filter' });
  await expect(moved.getByText('No longer in this filter', { exact: true })).toBeVisible();
  await expect(moved.getByText('Succeeded', { exact: true })).toBeVisible();
  await expect(moved.getByRole('button', { name: id, exact: true })).toBeVisible();
  offline = false;
  await page.getByRole('button', { name: 'Reload local journal' }).click();
  await expect(page.getByText('No matching transfers.')).toBeVisible();
  await expect(page.getByText('No longer in this filter')).toHaveCount(0);
  expect(posts).toBe(0);
});
