import type { APIRequestContext, Locator, Page } from '@playwright/test';
import { test, expect, grant, BASE_URL } from './test-helpers';
import { contextBackupSchema } from '../src/lib/api/schemas';

const account = 'fixture-account';
const detail = '/providers/' + account;
const reviewPath = '/transfers/impact';
const cors = { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin };
const button = (root: Page | Locator, name: string) =>
  root.getByRole('button', { name, exact: true });

// A second operator uses only this test's closed wallet and local PostgreSQL.
function operator(request: APIRequestContext, gateway: { url: string; token: string }) {
  const local = { headers: { Authorization: 'Bearer ' + gateway.token }, maxRedirects: 0 };
  const path = gateway.url + '/transfers';
  const revision = async () =>
    (await (await request.get(gateway.url + '/control/revision')).json()).revision;
  return {
    revision,
    async reserve(asset: string) {
      const review = await request.post(path + '/review', {
        ...local,
        data: {
          provider: account,
          from: 'funding',
          to: 'trading',
          amount: '1.000000000000000001',
          asset,
        },
      });
      expect(review.status()).toBe(200);
      const issued = await request.post(path, {
        ...local,
        data: { review: await review.json(), confirm: true },
      });
      expect(issued.status()).toBe(200);
      const row = await issued.json();
      expect(row.state).toBe('pending');
      return row.id as string;
    },
    async status(id: string) {
      const response = await request.get(path + '/' + id, local);
      expect(response.status()).toBe(200);
      return (await response.json()).state;
    },
    async settle(id: string) {
      const result = await request.post(path + '/' + id + '/check', {
        ...local,
        data: { scope: 'exchange' },
      });
      expect((await result.json()).state).toBe('succeeded');
    },
    async removeDependency() {
      const result = await request.delete(gateway.url + '/strategy/instances/wallet-user', {
        ...local,
        headers: { ...local.headers, 'X-Meltica-Revision': await revision() },
      });
      expect(result.ok()).toBe(true);
    },
  };
}

async function editAccount(page: Page, token: string) {
  await page.goto(BASE_URL + '/connections?provider=' + account);
  await grant(page, token);
  await button(page, 'Edit settings').click();
  const edit = page.getByRole('dialog', { name: 'Edit provider' });
  const clear = edit.getByRole('checkbox', {
    name: 'Clear stored credentials before applying these settings',
  });
  await clear.check();
  const open = button(edit, 'Review changes');
  await open.click();
  const dialog = page.getByRole('dialog', { name: 'Replace provider settings' });
  return { edit, open, clear, dialog, save: button(dialog, 'Save provider') };
}

function observe(page: Page) {
  const writes: string[] = [];
  page.on('request', (req) => {
    const url = new URL(req.url());
    if (url.port === '8880' && ['POST', 'PUT', 'DELETE'].includes(req.method()))
      writes.push(req.method() + ' ' + url.pathname);
  });
  return writes;
}

test('TC_033 - a new debit expires account approval both before submit and after the last local read', async ({
  page,
  gateway,
  request,
}) => {
  const other = operator(request, gateway);
  const writes = observe(page);
  const before = await other.revision();
  const { edit, open, dialog, save } = await editAccount(page, gateway.token);
  await expect(save).toBeEnabled();
  const first = await other.reserve('USDT');
  expect(await other.revision()).toBe(before);
  await save.click();
  const alert = dialog.getByRole('alert');
  await expect(alert).toContainText('Review transfers again');
  await expect(save).toBeDisabled();
  expect(writes).toEqual([]);
  await button(dialog, 'Cancel').click();
  await open.click();
  await expect(dialog.getByText(first, { exact: true })).toBeVisible();
  await expect(dialog).toContainText('1.000000000000000001 USDT');
  await expect(dialog).toContainText('Funding wallet → Trading account');
  let second = '';
  await page.route(
    (url) => url.pathname === detail,
    async (route) => {
      if (route.request().method() !== 'PUT' || second) return route.fallback();
      second = await other.reserve('ETH');
      return route.fallback();
    },
  );
  const rejection = page.waitForResponse(
    (r) => r.request().method() === 'PUT' && new URL(r.url()).pathname === detail,
  );
  await save.click();
  expect((await rejection).status()).toBe(412);
  await expect(alert).toContainText('Review transfers again');
  await expect(save).toBeDisabled();
  expect(await other.revision()).toBe(before);
  expect((await (await request.get(gateway.url + detail)).json()).credentialsConfigured).toBe(true);
  await button(dialog, 'Cancel').click();
  await open.click();
  for (const id of [first, second])
    await expect(dialog.getByText(id, { exact: true })).toBeVisible();
  expect(await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]))).not.toMatch(
    /reviewKey|000000000000000001/,
  );
  await save.click();
  await expect(edit).toBeHidden();
  expect((await (await request.get(gateway.url + detail)).json()).credentialsConfigured).toBe(
    false,
  );
  for (const id of [first, second]) expect(await other.status(id)).toBe('pending');
  expect(writes).toEqual(['PUT ' + detail, 'PUT ' + detail]);
});

test('TC_033 - restore checks only retired aliases and keeps the file and running providers on refusal', async ({
  page,
  gateway,
  request,
}) => {
  const other = operator(request, gateway);
  const snapshot = contextBackupSchema.parse(
    await (await request.get(gateway.url + '/context/backup')).json(),
  );
  snapshot.providers = snapshot.providers.filter((p) => p.name !== account);
  snapshot.lambdas = snapshot.lambdas.filter((l) => l.id !== 'wallet-user');
  const writes = observe(page);
  const reviews: string[][] = [];
  page.on('request', (r) => {
    const url = new URL(r.url());
    if (r.method() === 'GET' && url.pathname === reviewPath)
      reviews.push(url.searchParams.getAll('provider'));
  });
  await page.goto(BASE_URL + '/recovery');
  await grant(page, gateway.token);
  await page.getByLabel('Import JSON file').setInputFiles({
    name: 'retire-wallet.json',
    mimeType: 'application/json',
    buffer: Buffer.from(JSON.stringify(snapshot)),
  });
  await expect(page.getByText('Loaded retire-wallet.json')).toBeVisible();
  await button(page, 'Validate backup').click();
  const review = page.getByRole('dialog', { name: 'Review context replacement' });
  const final = page.getByRole('dialog', { name: 'Replace gateway context' });
  const submit = button(final, 'Replace context');
  await button(review, 'Review restore').click();
  await expect(submit).toBeEnabled();
  let hold = '';
  await page.route('**/context/backup', async (route) => {
    if (route.request().method() !== 'POST' || hold) return route.fallback();
    hold = await other.reserve('BTC');
    return route.fallback();
  });
  await submit.click();
  await expect(final.getByRole('alert')).toContainText('Review transfers again');
  await expect(submit).toBeDisabled();
  expect((await (await request.get(gateway.url + '/providers/fixture-books')).json()).running).toBe(
    true,
  );
  expect((await request.get(gateway.url + detail)).ok()).toBe(true);
  await button(final, 'Cancel').click();
  await expect(button(review, 'Review restore')).toBeDisabled();
  await button(review, 'Refresh comparison').click();
  await expect(review.getByText(hold, { exact: true })).toBeVisible();
  await button(review, 'Review restore').click();
  await expect(final.getByText(hold, { exact: true })).toBeVisible();
  await submit.click();
  await expect(page.getByText('Context restored', { exact: true })).toBeVisible();
  expect((await request.get(gateway.url + detail)).status()).toBe(404);
  expect(await other.status(hold)).toBe('pending');
  expect(reviews.length).toBeGreaterThan(1);
  for (const names of reviews) expect(names).toEqual([account]);
  expect(writes).toEqual(['POST /context/backup', 'POST /context/backup']);
});

test('TC_033 - a fresh review after reconnect is required on delete, but settlement alone does not invalidate it', async ({
  page,
  gateway,
  request,
}) => {
  const other = operator(request, gateway);
  await other.removeDependency();
  const writes = observe(page);
  await page.goto(BASE_URL + '/connections?provider=' + account);
  await grant(page, gateway.token);
  await button(page, 'Delete provider').click();
  const dialog = page.getByRole('dialog', { name: 'Delete provider' });
  const remove = button(dialog, 'Delete provider');
  await expect(remove).toBeEnabled();
  const first = await other.reserve('BTC');
  await page.evaluate(() => {
    window.dispatchEvent(new Event('offline'));
    window.dispatchEvent(new Event('online'));
  });
  await expect(dialog).toContainText('Review transfers again');
  await expect(remove).toBeDisabled();
  expect(writes).toEqual([]);
  await button(dialog, 'Cancel').click();
  await button(page, 'Delete provider').click();
  await expect(dialog.getByText(first, { exact: true })).toBeVisible();
  await other.settle(first);
  await remove.click();
  await expect(page.getByRole('heading', { name: 'Connections' })).toBeVisible();
  expect(await other.status(first)).toBe('succeeded');
  expect(writes).toEqual(['DELETE ' + detail]);
});

test('TC_033 - unreadable history is never treated as disabled, even with manual transfers off', async ({
  page,
  gateway,
}) => {
  const writes = observe(page);
  let broken = true,
    reads = 0;
  await page.route('**/transfers/status', (route) =>
    route.request().method() !== 'GET'
      ? route.fallback()
      : route.fulfill({ headers: cors, json: { enabled: false, history: true } }),
  );
  await page.route(
    (url) => url.pathname === reviewPath,
    (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      reads++;
      return broken
        ? route.fulfill({
            headers: cors,
            status: 503,
            json: {
              status: 'error',
              error: 'transfer_review_unavailable',
              message:
                'cannot verify unresolved transfers; restore journal access and review again',
            },
          })
        : route.fallback();
    },
  );
  const { dialog, save, open, edit, clear } = await editAccount(page, gateway.token);
  await expect(dialog.getByRole('alert')).toContainText('Cannot read the transfer journal');
  await expect(save).toBeDisabled();
  expect(writes).toEqual([]);
  broken = false;
  await button(dialog, 'Retry journal check').click();
  await expect(save).toBeEnabled();
  expect(reads).toBe(2);
  broken = true;
  await button(dialog, 'Cancel').click();
  await clear.uncheck();
  await open.click();
  await save.click();
  await expect(edit).toBeHidden();
  expect(reads).toBe(2);
  expect(writes).toEqual(['PUT ' + detail]);
});

test('TC_033 - a gateway without journal access is distinct from an unknown capability', async ({
  page,
  gateway,
}) => {
  const writes = observe(page);
  let known = false,
    reads = 0;
  await page.route('**/transfers/status', (route) =>
    route.request().method() !== 'GET'
      ? route.fallback()
      : route.fulfill(
          known
            ? { headers: cors, json: { enabled: false, history: false } }
            : { headers: cors, status: 503, json: { error: 'unavailable' } },
        ),
  );
  await page.route(
    (url) => url.pathname === reviewPath,
    (route) => {
      reads++;
      return route.fallback();
    },
  );
  const { dialog, save } = await editAccount(page, gateway.token);
  await expect(dialog.getByRole('alert')).toContainText('Cannot verify transfer availability');
  await expect(save).toBeDisabled();
  known = true;
  await button(dialog, 'Retry journal check').click();
  await expect(dialog).toContainText(
    'This gateway does not provide authenticated access to transfers or their history.',
  );
  await expect(save).toBeEnabled();
  expect(reads).toBe(0);
  expect(writes).toEqual([]);
});

test('TC_033 - a narrow review shows the whole affected set and never consumes replaced requests as a matching count', async ({
  page,
  gateway,
  request,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const other = operator(request, gateway);
  const writes = observe(page);
  const ids = [];
  for (let i = 0; i < 11; i++) ids.push(await other.reserve('ASSET-' + i));
  ids.sort();
  const { dialog, save } = await editAccount(page, gateway.token);
  await expect(dialog.getByText(ids[0], { exact: true })).toBeVisible();
  await expect(dialog.getByText(ids[10], { exact: true })).toHaveCount(0);
  await expect(dialog).toContainText('1–10 of 11');
  await button(dialog, 'Next page').click();
  await expect(dialog.getByText(ids[10], { exact: true })).toBeVisible();
  await expect(dialog).toContainText('11–11 of 11');
  expect(await dialog.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
  await other.settle(ids[0]);
  await other.reserve('NEW');
  await save.click();
  await expect(dialog.getByRole('alert')).toContainText('Review transfers again');
  await expect(save).toBeDisabled();
  expect(writes).toEqual([]);
});

test('TC_033 - a failed journal read at the write boundary is a refusal, not an ambiguous provider receipt', async ({
  page,
  gateway,
}) => {
  const writes = observe(page);
  const { dialog, save, edit, open } = await editAccount(page, gateway.token);
  await expect(save).toBeEnabled();
  await page.route(
    (url) => url.pathname === detail,
    (route) => {
      if (route.request().method() !== 'PUT') return route.fallback();
      return route.fulfill({
        headers: cors,
        status: 503,
        json: {
          status: 'error',
          error: 'transfer_review_unavailable',
          message: 'cannot verify unresolved transfers; restore journal access and review again',
        },
      });
    },
  );
  await save.click();
  await expect(dialog.getByRole('alert')).toContainText('Cannot read the transfer journal');
  await expect(dialog).not.toContainText('Action not confirmed');
  await expect(dialog).not.toContainText('Some changes may already be in effect.');
  await expect(dialog).not.toContainText('Configuration write unverified');
  await expect(save).toBeDisabled();
  await button(dialog, 'Cancel').click();
  await expect(open).toBeEnabled();
  await expect(
    edit.getByRole('checkbox', { name: 'Clear stored credentials before applying these settings' }),
  ).toBeChecked();
  expect(writes).toEqual(['PUT ' + detail]);
});

test('TC_033 - a settled debit can empty the last page without erasing earlier unresolved transfers', async ({
  page,
  gateway,
  request,
}) => {
  const other = operator(request, gateway);
  const writes = observe(page);
  for (let i = 0; i < 26; i++) await other.reserve('ASSET-' + i);
  await page.goto(BASE_URL + '/transfers');
  await grant(page, gateway.token);
  const state = page.getByRole('combobox', { name: 'State', exact: true });
  await state.selectOption('unresolved');
  const journal = page.getByRole('table', { name: 'Transfer journal' });
  const entries = journal.getByRole('button', { name: /^[a-f0-9-]{36}$/ });
  await expect(entries).toHaveCount(25);
  const restore = button(page, 'Back to page controls');
  await restore.press('Enter');
  const next = button(page, 'Next page');
  await expect(next).toBeFocused();
  await expect(next).toBeInViewport();
  await next.press('Enter');
  await expect(entries).toHaveCount(1);
  await expect(next).toBeFocused();
  const id = await entries.innerText();
  await expect(page.getByText('Showing 26–26')).toBeVisible();
  await other.settle(id);
  await page.route(
    (u) => u.pathname === '/transfers' && u.searchParams.get('offset') === '25',
    (route) =>
      route.fulfill({
        status: 503,
        headers: cors,
        json: { error: 'journal unavailable' },
      }),
    { times: 1 },
  );
  await entries.press('Enter');
  await expect(
    page.getByRole('dialog', { name: 'Transfer result' }).getByText('Succeeded', { exact: true }),
  ).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(
    page.getByText('Transfer journal update failed. Showing the last response.'),
  ).toBeVisible();
  await expect(page.getByText('No longer in this filter')).toBeVisible();
  await expect(page.getByText('Showing 26–26')).toHaveCount(0);
  await expect(button(page, 'Previous page')).toBeEnabled();
  await button(page, 'Reload local journal').click();
  await expect(page.getByText('This page has no results.')).toBeVisible();
  await expect(page.getByText('No matching transfers.')).toHaveCount(0);
  await button(page, 'First page').press('Enter');
  await expect(entries).toHaveCount(25);
  await expect(journal.getByText(id)).toHaveCount(0);
  await expect(state).toHaveValue('unresolved');
  expect(writes).toEqual([]);
});
