import type { Page } from '@playwright/test';
import { test, expect, BASE_URL, grant } from './test-helpers';
import { contextBackupSchema } from '../src/lib/api/schemas';

test('TC_022 - restore a sanitized backup, reject malformed files and isolate orders when replacing trading scope', async ({
  page,
  gateway,
  request,
}) => {
  await page.goto(BASE_URL + '/recovery');
  await grant(page, gateway.token);
  const before = await (await request.get(gateway.url + '/strategy/instances/prior-orders')).json();
  const downloading = page.waitForEvent('download');
  await page.getByRole('button', { name: 'Download JSON' }).click();
  const stream = await (await downloading).createReadStream();
  const parts: Buffer[] = [];
  for await (const part of stream) parts.push(part);
  const original = Buffer.concat(parts).toString('utf8');
  expect(original).not.toMatch(/api_key|api_secret|passphrase|originId/);
  const snapshot = contextBackupSchema.parse(JSON.parse(original));
  expect(snapshot.lambdas.map((x) => x.id)).toContain('prior-orders');
  const file = page.getByLabel('Import JSON file');
  const validate = page.getByRole('button', { name: 'Validate backup' });
  const review = page.getByRole('dialog', { name: 'Review context replacement' });
  const upload = async (raw: string, name: string) => {
    await file.setInputFiles({ name, mimeType: 'application/json', buffer: Buffer.from(raw) });
    await expect(page.getByText('Loaded ' + name, { exact: true })).toBeVisible();
  };
  await file.setInputFiles({
    name: 'partial.json',
    mimeType: 'application/json',
    buffer: Buffer.from('{"providers":[]}'),
  });
  await expect(page.getByText('Import failed', { exact: true })).toBeVisible();
  await expect(validate).toBeDisabled();
  await expect(page.getByRole('main').getByRole('alert')).toContainText('lambdas');
  await page.getByRole('button', { name: 'Use plain text' }).click();
  await page.getByRole('textbox', { name: 'Backup JSON' }).fill('{"providers":[]}');
  await validate.click();
  await expect(page.getByText('Validation failed', { exact: true })).toBeVisible();
  await expect(review).toHaveCount(0);
  const target = snapshot.lambdas.find((l) => l.id === 'prior-orders')!;
  target.scope['fixture-books'].symbols = ['ETH-USDT'];
  target.strategy.config.passphrase = 'discarded-test-value';
  snapshot.risk.maxPositionSize = '751';
  await upload(JSON.stringify(snapshot), 'scoped.json');
  await validate.click();
  await expect(review.getByText('Instances with open orders')).toBeVisible();
  await review.getByText('Review sanitized definitions').click();
  await expect(review).not.toContainText('discarded-test-value');
  await review.getByRole('button', { name: 'Review restore' }).click();
  const replace = page.getByRole('dialog', { name: 'Replace gateway context' });
  await expect(replace.getByText(/Open orders are not canceled/)).toBeVisible();
  await expect(replace.getByRole('table', { name: 'Risk limit changes' })).toContainText('751');
  await expect(replace.getByText('prior-orders', { exact: true })).toBeVisible();
  await replace.getByRole('button', { name: 'Replace context' }).click();
  await expect(page.getByText('Context restored', { exact: true }).first()).toBeVisible();
  const after = await (await request.get(gateway.url + '/strategy/instances/prior-orders')).json();
  expect(after).toMatchObject({ running: false, openOrders: 0, scope: target.scope });
  expect(after.originId).not.toBe(before.originId);
  expect(after.strategy.config).not.toHaveProperty('passphrase');
  const controls = await (await request.get(gateway.url + '/risk/limits')).json();
  expect(controls.limits.maxPositionSize).toBe('751');
  expect(controls.state.reservations).toBe(1);
  const journal = await request.get(gateway.url + '/orders?archived=true', {
    headers: { authorization: 'Bearer ' + gateway.token },
    maxRedirects: 0,
  });
  expect((await journal.json()).orders[0].originId).toBe(before.originId);
  await page.getByRole('link', { name: 'Review connections' }).click();
  await expect(page.getByRole('row', { name: /fixture-books/ })).toContainText('Stopped');
});

test('TC_022 - removing connections discloses lost balances and remaining transfer holds before restore', async ({
  page,
  gateway,
  request,
}) => {
  await page.goto(BASE_URL + '/recovery');
  await grant(page, gateway.token);
  const source = await (await request.get(gateway.url + '/context/backup')).json();
  expect(source.providers.length).toBeGreaterThan(0);
  const snapshot = { ...source, providers: [], lambdas: [] };
  await page.getByLabel('Import JSON file').setInputFiles({
    name: 'empty.json',
    mimeType: 'application/json',
    buffer: Buffer.from(JSON.stringify(snapshot)),
  });
  await expect(page.getByText('Loaded empty.json', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Validate backup' }).click();
  const review = page.getByRole('dialog', { name: 'Review context replacement' });
  await expect(review).toContainText('balance history');
  await expect(review).toContainText('original connection name and account');
  await review.getByRole('button', { name: 'Review restore' }).click();
  const final = page.getByRole('dialog', { name: 'Replace gateway context' });
  await expect(final).toContainText('balance history');
  await final.getByRole('button', { name: 'Cancel' }).click();
  await review.getByRole('button', { name: 'Cancel' }).click();
  const after = await (await request.get(gateway.url + '/context/backup')).json();
  expect(after).toEqual(source);
});

test.describe('Unverified storage receipt', () => {
  test.use({ loseRestoreReceipt: true, viewport: { width: 390, height: 844 } });

  test('TC_022 - keep recovery visible after a missing receipt without repeating the import', async ({
    page,
    gateway,
    request,
  }) => {
    const source = await (await request.get(gateway.url + '/context/backup')).json();
    source.risk.maxPositionSize = '888';
    let writes = 0;
    page.on('request', (req) => {
      if (req.method() === 'POST' && new URL(req.url()).pathname === '/context/backup') writes++;
    });
    await page.goto(BASE_URL + '/recovery');
    await grant(page, gateway.token);
    await page.getByLabel('Import JSON file').setInputFiles({
      name: 'update.json',
      mimeType: 'application/json',
      buffer: Buffer.from(JSON.stringify(source)),
    });
    await expect(page.getByText('Loaded update.json', { exact: true })).toBeVisible();
    await page.getByRole('button', { name: 'Validate backup' }).click();
    const review = page.getByRole('dialog', { name: 'Review context replacement' });
    await review.getByRole('button', { name: 'Review restore' }).click();
    const replace = page.getByRole('dialog', { name: 'Replace gateway context' });
    const submit = replace.getByRole('button', { name: 'Replace context' });
    await submit.click();
    await expect(replace.getByRole('alert')).toContainText('Do not retry');
    await expect(submit).toBeDisabled();
    await expect(replace).not.toContainText('receipt-test-detail');
    await replace.getByRole('button', { name: 'Cancel' }).click();
    await expect(review.getByRole('button', { name: 'Review restore' })).toBeDisabled();
    await review.getByRole('button', { name: 'Cancel' }).click();
    await expect(page.getByRole('button', { name: 'Download JSON' })).toBeDisabled();
    await expect(page.getByRole('button', { name: 'Validate backup' })).toBeDisabled();
    await expect(page.getByText('Loaded update.json', { exact: true })).toBeVisible();
    const notice = page
      .getByRole('main')
      .getByRole('alert')
      .filter({ hasText: 'Restore outcome unverified' });
    await expect(notice).toContainText('Verify the database');
    await expect(page.getByText('Context restored', { exact: true })).toHaveCount(0);
    expect((await (await request.get(gateway.url + '/control/revision')).json()).contextState).toBe(
      'restore_unverified',
    );
    expect(
      (await (await request.get(gateway.url + '/risk/limits')).json()).limits.maxPositionSize,
    ).toBe('250');
    await page.goto(BASE_URL + '/transfers');
    await expect(notice).toBeVisible();
    await expect(page.getByText('Manual transfers unavailable', { exact: true })).toBeVisible();
    await page.getByRole('button', { name: '简体中文' }).click();
    await page.reload();
    await expect(
      page.getByRole('main').getByRole('alert').filter({ hasText: '恢复结果尚未核实' }),
    ).toContainText('核对数据库');
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth),
    ).toBe(true);
    expect(writes).toBe(1);
  });
});

test('TC_022 - a lost HTTP receipt invalidates the approval, not the gateway', async ({
  page,
  gateway,
  request,
}) => {
  const next = await (await request.get(gateway.url + '/context/backup')).json();
  next.risk.maxPositionSize = '913';
  await page.goto(BASE_URL + '/recovery');
  await grant(page, gateway.token);
  await page.getByLabel('Import JSON file').setInputFiles({
    name: 'one.json',
    mimeType: 'application/json',
    buffer: Buffer.from(JSON.stringify(next)),
  });
  await expect(page.getByText('Loaded one.json', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Validate backup' }).click();
  const review = page.getByRole('dialog', { name: 'Review context replacement' });
  await review.getByRole('button', { name: 'Review restore' }).click();
  const modal = page.getByRole('dialog', { name: 'Replace gateway context' });
  const button = modal.getByRole('button', { name: 'Replace context' });
  let sends = 0;
  await page.route('**/context/backup', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    sends++;
    const res = await route.fetch({ url: gateway.url + '/context/backup', maxRedirects: 0 });
    expect(res.status()).toBe(200);
    expect(await res.json()).toEqual({ status: 'restored' });
    await route.abort('failed');
  });
  await button.click();
  await expect(modal.getByRole('alert')).toContainText('No restore receipt');
  await expect(button).toBeDisabled();
  await expect(page.getByText('Restore failed', { exact: true })).toHaveCount(0);
  await expect(page.getByText('Context restored', { exact: true })).toHaveCount(0);
  await modal.getByRole('button', { name: 'Cancel' }).click();
  await expect(review.getByRole('button', { name: 'Review restore' })).toBeDisabled();
  await expect(review).toContainText('No restore receipt');
  const recorded = await (await request.get(gateway.url + '/context/backup')).json();
  expect(recorded.risk.maxPositionSize).toBe('913');
  const status = await (await request.get(gateway.url + '/control/revision')).json();
  expect(status.contextState).toBe('ready');
  await review.getByRole('button', { name: 'Refresh comparison' }).click();
  await expect(review.getByRole('button', { name: 'Review restore' })).toBeEnabled();
  await review.getByRole('button', { name: 'Cancel' }).click();
  await expect(page.getByRole('button', { name: 'View JSON' })).toBeEnabled();
  await expect(page.getByText('Loaded one.json', { exact: true })).toBeVisible();
  expect(sends).toBe(1);
});

test('TC_022 - a second tab invalidates the displayed snapshot and cannot revive an earlier success', async ({
  page,
  gateway,
  request,
}) => {
  await page.clock.install();
  await page.goto(BASE_URL + '/recovery');
  await grant(page, gateway.token);
  const source = await (await request.get(gateway.url + '/context/backup')).json();
  await page.getByLabel('Import JSON file').setInputFiles({
    name: 'old.json',
    mimeType: 'application/json',
    buffer: Buffer.from(JSON.stringify(source)),
  });
  await expect(page.getByText('Loaded old.json', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Validate backup' }).click();
  await page.getByRole('button', { name: 'Review restore' }).click();
  await page.getByRole('button', { name: 'Replace context' }).click();
  const restored = page.getByRole('main').getByText('Context restored', { exact: true });
  await expect(restored).toBeVisible();
  await page.getByRole('button', { name: 'View JSON' }).click();
  const dialog = page.getByRole('dialog', { name: 'Context snapshot' });
  await expect(dialog).toBeVisible();
  // Model the recovery transition separately from the durable receipt
  // test. Read the updated context from this test's actual gateway.
  const rev = await (await request.get(gateway.url + '/control/revision')).json();
  const update = await request.delete(gateway.url + '/strategy/instances/wallet-user', {
    headers: { authorization: 'Bearer ' + gateway.token, 'X-Meltica-Revision': rev.revision },
    maxRedirects: 0,
  });
  expect(update.status()).toBe(200);
  let uncertain = true;
  await page.route('**/control/revision', (route) => {
    if (!uncertain || route.request().method() !== 'GET') return route.fallback();
    return route.fulfill({
      status: 200,
      headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
      json: { revision: 'pending', contextState: 'restore_unverified' },
    });
  });
  await page.clock.fastForward(16000);
  await expect(dialog).toHaveCount(0);
  await expect(
    page.getByRole('alert').filter({ hasText: 'Restore outcome unverified' }),
  ).toBeVisible();
  await expect(restored).toHaveCount(0);
  uncertain = false;
  const readback = page.waitForResponse(
    (r) => new URL(r.url()).pathname === '/context/backup' && r.status() === 200,
  );
  await page.getByRole('button', { name: 'Check gateway again' }).click();
  expect((await (await readback).json()).lambdas).toHaveLength(source.lambdas.length - 1);
  await expect(page.getByRole('button', { name: 'View JSON' })).toBeEnabled();
  await expect(restored).toHaveCount(0);
  await expect(dialog).toHaveCount(0);
  await expect(page.getByText('Dynamic instances', { exact: true }).locator('..')).toContainText(
    '1',
  );
});

for (const action of ['download', 'restore'] as const) {
  test(
    'TC_022 - ignore a late ' + action + ' response after context verification changes',
    async ({ page, gateway, request }) => {
      await page.clock.install();
      await page.goto(BASE_URL + '/recovery');
      await grant(page, gateway.token);
      const source = await (await request.get(gateway.url + '/context/backup')).json();
      await page.getByLabel('Import JSON file').setInputFiles({
        name: 'keep.json',
        mimeType: 'application/json',
        buffer: Buffer.from(JSON.stringify(source)),
      });
      await expect(page.getByText('Loaded keep.json', { exact: true })).toBeVisible();
      if (action === 'restore') {
        await page.getByRole('button', { name: 'Validate backup' }).click();
        await page.getByRole('button', { name: 'Review restore' }).click();
      }
      let release!: () => void, ready!: () => void;
      const wait = new Promise<void>((resolve) => {
        release = resolve;
      });
      const received = new Promise<void>((resolve) => {
        ready = resolve;
      });
      const method = action === 'restore' ? 'POST' : 'GET';
      let pending = false;
      await page.route('**/context/backup', async (route) => {
        if (pending || route.request().method() !== method) return route.fallback();
        pending = true;
        const response = await route.fetch({
          url: gateway.url + '/context/backup',
          maxRedirects: 0,
        });
        expect(response.status()).toBe(200);
        ready();
        await wait;
        await route.fulfill({ response });
      });
      const downloads: string[] = [];
      page.on('download', (item) => downloads.push(item.suggestedFilename()));
      // Start close enough to the next status poll that the held response
      // is still inside the browser's eight-second transport deadline.
      await page.clock.fastForward(12000);
      await page
        .getByRole('button', { name: action === 'download' ? 'Download JSON' : 'Replace context' })
        .click();
      await received;
      let unverified = true;
      await page.route('**/control/revision', (route) => {
        if (!unverified || route.request().method() !== 'GET') return route.fallback();
        return route.fulfill({
          status: 200,
          headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
          json: { revision: 'pending', contextState: 'restore_unverified' },
        });
      });
      try {
        await page.clock.fastForward(4200);
        // The active modal makes the page underneath inert. Its own
        // warning must be visible while the earlier request is outstanding.
        await expect(
          page.getByText('Restore outcome unverified', { exact: true }).last(),
        ).toBeVisible();
      } finally {
        release();
      }
      await expect(page.getByText('Submitting…', { exact: true })).toHaveCount(0);
      await expect(page.getByText('Reading a fresh snapshot…', { exact: true })).toHaveCount(0);
      await expect(page.getByText('Context restored', { exact: true })).toHaveCount(0);
      await expect(page.getByText('Snapshot download requested', { exact: true })).toHaveCount(0);
      for (let n = 0; n < 2 && (await page.getByRole('dialog').count()); n++) {
        await page.getByRole('dialog').last().getByRole('button', { name: 'Cancel' }).click();
      }
      unverified = false;
      await page.getByRole('button', { name: 'Check gateway again' }).click();
      await expect(page.getByRole('button', { name: 'Validate backup' })).toBeEnabled();
      await expect(page.getByText('Loaded keep.json', { exact: true })).toBeVisible();
      await expect(page.getByText('Context restored', { exact: true })).toHaveCount(0);
      expect(downloads).toEqual([]);
    },
  );
}

test('TC_022 - a backup cannot turn a nonzero price band into zero', async ({
  page,
  gateway,
  request,
}) => {
  const initial = await (await request.get(gateway.url + '/context/backup')).json();
  const original = JSON.stringify(initial);
  const raw = original.replace(/("priceBandPercent":)[^,}]+/, (_, key) => key + '1e-400');
  expect(raw).not.toBe(original);
  let sent = 0;
  page.on('request', (req) => {
    if (req.method() === 'POST' && new URL(req.url()).pathname === '/context/backup') sent++;
  });
  await page.goto(BASE_URL + '/recovery');
  await grant(page, gateway.token);
  await page
    .getByLabel('Import JSON file')
    .setInputFiles({ name: 'risk.json', mimeType: 'application/json', buffer: Buffer.from(raw) });
  await expect(page.getByText('Import failed', { exact: true })).toBeVisible();
  await expect(page.getByRole('main').getByRole('alert')).toContainText(
    'cannot be represented safely',
  );
  await expect(page.getByRole('button', { name: 'Validate backup' })).toBeDisabled();
  await expect(page.getByRole('dialog', { name: 'Review context replacement' })).toHaveCount(0);
  expect(sent).toBe(0);
});

async function importDraft(page: Page, token: string, content: unknown, name: string) {
  await page.goto(BASE_URL + '/recovery');
  await grant(page, token);
  await expect(page.getByText('Dynamic instances', { exact: true })).toBeVisible();
  await page.getByLabel('Import JSON file').setInputFiles({
    name,
    mimeType: 'application/json',
    buffer: Buffer.from(JSON.stringify(content)),
  });
  const loaded = page.getByText('Loaded ' + name, { exact: true });
  await expect(loaded).toBeVisible();
  return loaded;
}

async function confirmDraft(page: Page, token: string, content: unknown, name: string) {
  const loaded = await importDraft(page, token, content, name);
  await page.getByRole('button', { name: 'Validate backup' }).click();
  const review = page.getByRole('dialog', { name: 'Review context replacement' });
  await review.getByRole('button', { name: 'Review restore' }).click();
  const final = page.getByRole('dialog', { name: 'Replace gateway context' });
  const submit = final.getByRole('button', { name: 'Replace context' });
  return { loaded, review, final, submit };
}

test('TC_022 - a gateway rejection consumes the restore confirmation and preserves the imported draft', async ({
  page,
  gateway,
  request,
}) => {
  const next = await (await request.get(gateway.url + '/context/backup')).json();
  next.risk.maxPositionSize = '913';
  const { loaded, review, final, submit } = await confirmDraft(
    page,
    gateway.token,
    next,
    'saved.json',
  );
  let sends = 0;
  await page.route('**/context/backup', (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    sends++;
    return route.fulfill({
      status: 500,
      headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
      json: {
        status: 'error',
        error: 'context_resume_failed',
        message:
          'restore failed; at least one previous instance could not resume, verify stopped instances',
      },
    });
  });
  await submit.click();
  await expect(final.getByRole('alert')).toContainText('could not resume');
  await expect(submit).toBeDisabled();
  await final.getByRole('button', { name: 'Cancel' }).click();
  await expect(review.getByRole('alert')).toContainText('Request failed');
  await expect(review.getByRole('alert')).toContainText('could not resume');
  await expect(review.getByRole('button', { name: 'Review restore' })).toBeDisabled();
  await review.getByRole('button', { name: 'Refresh comparison' }).click();
  await expect(review.getByRole('button', { name: 'Review restore' })).toBeEnabled();
  await review.getByRole('button', { name: 'Cancel' }).click();
  await expect(loaded).toBeVisible();
  await expect(page.getByText('Context restored', { exact: true })).toHaveCount(0);
  expect(sends).toBe(1);
});

test('TC_022 - a restore receipt describes that instant, not the current provider state', async ({
  page,
  gateway,
  request,
}) => {
  const next = await (await request.get(gateway.url + '/context/backup')).json();
  const { submit } = await confirmDraft(page, gateway.token, next, 'before.json');
  let posted = 0;
  await page.route('**/context/backup', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    posted++;
    const response = await route.fetch({ url: gateway.url + '/context/backup', maxRedirects: 0 });
    expect(response.status()).toBe(200);
    const rev = await (await request.get(gateway.url + '/control/revision')).json();
    const started = await request.post(gateway.url + '/providers/fixture-books/start', {
      headers: { authorization: 'Bearer ' + gateway.token, 'X-Meltica-Revision': rev.revision },
      maxRedirects: 0,
    });
    expect(started.status()).toBe(202);
    await expect
      .poll(
        async () =>
          (await (await request.get(gateway.url + '/providers/fixture-books')).json()).running,
      )
      .toBe(true);
    await route.fulfill({ response });
  });
  await submit.click();
  await expect(page.getByText('Context restored', { exact: true })).toBeVisible();
  await expect(page.getByRole('main')).not.toContainText(
    'Dynamic providers and instances are stopped.',
  );
  await expect(page.getByRole('main')).toContainText('were stopped at restore time');
  await page.getByRole('link', { name: 'Review connections' }).click();
  await expect(page.getByRole('row', { name: /fixture-books/ })).toContainText('Running');
  expect(posted).toBe(1);
});

test('TC_022 - an ambiguous success after a real restore retains the draft and allows only a new comparison', async ({
  page,
  gateway,
  request,
}) => {
  const next = await (await request.get(gateway.url + '/context/backup')).json();
  next.risk.priceBandPercent = 0;
  await page.setViewportSize({ width: 390, height: 844 });
  const { loaded, review, final, submit } = await confirmDraft(
    page,
    gateway.token,
    next,
    'draft.json',
  );
  let sends = 0;
  await page.route('**/context/backup', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    sends++;
    const response = await route.fetch({ url: gateway.url + '/context/backup', maxRedirects: 0 });
    expect(response.status()).toBe(200);
    await route.fulfill({ response, status: 202 });
  });
  await submit.click();
  await expect(final.getByRole('alert')).toContainText('No restore receipt');
  await expect(final.getByRole('alert')).toBeInViewport({ ratio: 1 });
  await expect(submit).toBeDisabled();
  await final.getByRole('button', { name: 'Cancel' }).click();
  await expect(review.getByRole('button', { name: 'Review restore' })).toBeDisabled();
  await review.getByRole('button', { name: 'Refresh comparison' }).click();
  await expect(review.getByRole('button', { name: 'Review restore' })).toBeEnabled();
  await expect(review).toContainText('No limit changes.');
  await review.getByRole('button', { name: 'Cancel' }).click();
  await expect(loaded).toBeVisible();
  await expect(page.getByText('Context restored', { exact: true })).toHaveCount(0);
  expect(
    (await (await request.get(gateway.url + '/risk/limits')).json()).limits.priceBandPercent,
  ).toBe(0);
  expect(sends).toBe(1);
});

test('TC_022 - a direct export warning supersedes a successful restore before the next status poll', async ({
  page,
  gateway,
  request,
}) => {
  const next = await (await request.get(gateway.url + '/context/backup')).json();
  const { submit } = await confirmDraft(page, gateway.token, next, 'applied.json');
  await submit.click();
  const restored = page.getByText('Context restored', { exact: true });
  await expect(restored).toBeVisible();
  let unavailable = true;
  await page.route('**/context/backup', (route) => {
    if (route.request().method() !== 'GET' || !unavailable) return route.fallback();
    return route.fulfill({
      status: 503,
      headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
      json: {
        status: 'error',
        error: 'context_restore_unverified',
        message:
          'context restore outcome unverified; check the database before restarting the gateway',
      },
    });
  });
  await page.getByRole('button', { name: 'View JSON' }).click();
  const check = page.getByRole('button', { name: 'Check gateway again' });
  await expect(check).toBeVisible();
  await expect(restored).toHaveCount(0);
  await expect(page.getByText('Dynamic instances', { exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Validate backup' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Download JSON' })).toBeDisabled();
  unavailable = false;
  await check.click();
  await expect(page.getByText('Dynamic instances', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Download JSON' })).toBeEnabled();
  await expect(restored).toHaveCount(0);
});

test('TC_022 - a failed comparison keeps its file but clears unverified guidance after a new reading', async ({
  page,
  gateway,
  request,
}) => {
  const next = await (await request.get(gateway.url + '/context/backup')).json();
  const loaded = await importDraft(page, gateway.token, next, 'compare.json');
  let unavailable = true;
  await page.route('**/context/backup', (route) => {
    if (route.request().method() !== 'GET' || !unavailable) return route.fallback();
    return route.fulfill({
      status: 503,
      headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
      json: { status: 'error', error: 'context_restore_unverified' },
    });
  });
  const validate = page.getByRole('button', { name: 'Validate backup' });
  await validate.click();
  const check = page.getByRole('button', { name: 'Check gateway again' });
  await expect(check).toBeVisible();
  await expect(validate).toBeDisabled();
  unavailable = false;
  await check.click();
  await expect(page.getByText('Dynamic instances', { exact: true })).toBeVisible();
  await expect(validate).toBeEnabled();
  await expect(page.getByText('Restore outcome unverified', { exact: true })).toHaveCount(0);
  await expect(loaded).toBeVisible();
  await validate.click();
  const review = page.getByRole('dialog', { name: 'Review context replacement' });
  await expect(review).toBeVisible();
  await review.getByRole('button', { name: 'Cancel' }).click();
});

test('TC_022 - losing journal authorization during the final read never submits the comparison', async ({
  page,
  gateway,
  request,
}) => {
  const snapshot = await (await request.get(gateway.url + '/context/backup')).json();
  const loaded = await importDraft(
    page,
    gateway.token,
    { ...snapshot, providers: [], lambdas: [] },
    'retire.json',
  );
  await page.getByRole('button', { name: 'Validate backup' }).click();
  const review = page.getByRole('dialog', { name: 'Review context replacement' });
  const lastRead = page.waitForResponse(
    (r) =>
      new URL(r.url()).pathname === '/transfers/impact' && r.request().method() === 'GET' && r.ok(),
  );
  await review.getByRole('button', { name: 'Review restore' }).click();
  await lastRead;
  const final = page.getByRole('dialog', { name: 'Replace gateway context' });
  const submit = final.getByRole('button', { name: 'Replace context' });
  await expect(submit).toBeEnabled();
  let release!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  let held = false,
    sends = 0;
  await page.route('**/context/backup', async (route) => {
    if (route.request().method() === 'POST') {
      sends++;
      return route.abort('failed');
    }
    if (route.request().method() !== 'GET' || held) return route.fallback();
    held = true;
    const response = await route.fetch({ url: gateway.url + '/context/backup', maxRedirects: 0 });
    await wait;
    await route.fulfill({ response });
  });
  try {
    await submit.click();
    await expect.poll(() => held).toBe(true);
    await page.route(
      (url) => url.pathname === '/transfers/impact',
      (route) => {
        if (route.request().method() !== 'GET') return route.fallback();
        return route.fulfill({
          status: 401,
          headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
          json: { error: 'missing or invalid bearer token' },
        });
      },
    );
    await page.evaluate(() => {
      window.dispatchEvent(new Event('offline'));
      window.dispatchEvent(new Event('online'));
    });
    await expect(final.getByRole('alert')).toContainText('Access changed.');
  } finally {
    release();
  }
  await expect(submit).toBeDisabled();
  await final.getByRole('button', { name: 'Cancel' }).click();
  await expect(review.getByRole('button', { name: 'Review restore' })).toBeDisabled();
  await review.getByRole('button', { name: 'Cancel' }).click();
  await expect(loaded).toBeVisible();
  expect(sends).toBe(0);
});

test('TC_022 - a starting connection must finish before the replacement can be reviewed', async ({
  page,
  gateway,
  request,
}) => {
  const next = await (await request.get(gateway.url + '/context/backup')).json();
  await importDraft(page, gateway.token, next, 'check.json');
  let phase: 'inconsistent' | 'starting' | 'ready' = 'inconsistent';
  let sent = 0;
  await page.route(
    (url) => url.pathname === '/providers',
    async (route) => {
      if (route.request().method() !== 'GET' || phase === 'ready') return route.fallback();
      const response = await route.fetch({ url: gateway.url + '/providers', maxRedirects: 0 });
      const data = await response.json();
      const provider = data.providers.find((p: { name: string }) => p.name === 'fixture-books');
      expect(provider.instrumentCount).toBeGreaterThan(0);
      // A connection can retain a cached catalog during startup, but
      // the public inventory cannot count those instruments as live.
      if (phase === 'starting') provider.instrumentCount = 0;
      provider.status = 'starting';
      provider.running = false;
      provider.executionReady = false;
      await route.fulfill({ response, json: data });
    },
  );
  page.on('request', (req) => {
    if (req.method() === 'POST' && new URL(req.url()).pathname === '/context/backup') sent++;
  });
  const validate = page.getByRole('button', { name: 'Validate backup' });
  await validate.click();
  const review = page.getByRole('dialog', { name: 'Review context replacement' });
  await expect(
    page.getByRole('alert').filter({ hasText: 'Cannot compare with the current context' }),
  ).toContainText('unexpected data at providers.');
  await expect(review).toHaveCount(0);
  expect(sent).toBe(0);
  phase = 'starting';
  await validate.click();
  const proceed = review.getByRole('button', { name: 'Review restore' });
  await expect(proceed).toBeDisabled();
  await expect(review).toContainText('Wait for these connections');
  await expect(review.getByText('Providers to stop').locator('..')).not.toContainText(
    'fixture-books',
  );
  phase = 'ready';
  await review.getByRole('button', { name: 'Refresh comparison' }).click();
  await expect(proceed).toBeEnabled();
  await expect(review.getByText('Providers to stop').locator('..')).toContainText('fixture-books');
  await review.getByRole('button', { name: 'Cancel' }).click();
  expect(sent).toBe(0);
});
