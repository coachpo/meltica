import type { Page } from '@playwright/test';
import { barrier } from '../scripts/testing/barrier';
import { test, expect, BASE_URL, grant } from './test-helpers';

const headers = { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin };

async function controlReads(page: Page, path: string) {
  let refused = false;
  await page.route(
    (url) => url.pathname === path,
    (route) => {
      if (route.request().method() !== 'GET' || !refused) return route.fallback();
      return route.fulfill({ status: 403, headers, json: { error: 'No fresh read' } });
    },
  );
  return (value: boolean) => {
    refused = value;
  };
}

test('TC_037 - instance inventory keeps history links but cannot report cached states or totals as current', async ({
  page,
  gateway,
  request,
}) => {
  const { originId } = await (
    await request.get(gateway.url + '/strategy/instances/prior-orders')
  ).json();
  const fail = await controlReads(page, '/strategy/instances');
  await page.goto(BASE_URL + '/instances');
  const row = page.getByRole('row', { name: /prior-orders/ });
  const refresh = page.getByRole('button', { name: 'Refresh instances', exact: true });
  await expect(row).toContainText('Dry run');
  await expect(row).toContainText('Stopped');
  fail(true);
  await refresh.click();
  await expect(page.getByText('Instances update failed.', { exact: false })).toBeVisible();
  await expect(row.getByText('Unknown', { exact: true })).toBeVisible();
  await expect(row).not.toContainText('Dry run');
  await expect(row).not.toContainText('Stopped');
  await expect(page.getByText(/2 of 2 instances · 0 running/)).toHaveCount(0);
  await expect(row.getByRole('button', { name: 'Start instance prior-orders' })).toBeDisabled();
  await expect(
    row.getByRole('link', { name: 'Orders from this definition', exact: true }),
  ).toHaveAttribute('href', '/orders?origin=' + originId + '&state=all');
  await expect(row.getByRole('link', { name: 'Orders', exact: true })).toHaveAttribute(
    'href',
    /instance=prior-orders.*tab=orders/,
  );
  fail(false);
  await refresh.click();
  await expect(row).toContainText('Stopped');
  await expect(row).toContainText('Dry run');
  await expect(row.getByRole('button', { name: 'Start instance prior-orders' })).toBeEnabled();
});

test('TC_037 - failed instance detail cannot claim a current state, pin count or open order count', async ({
  page,
  gateway,
  request,
}) => {
  const { originId } = await (
    await request.get(gateway.url + '/strategy/instances/prior-orders')
  ).json();
  const fail = await controlReads(page, '/strategy/instances/prior-orders');
  await page.goto(BASE_URL + '/instances?instance=prior-orders');
  const refresh = page.getByRole('button', { name: 'Refresh instance', exact: true });
  const running = page.getByText('Running on this hash', { exact: true }).locator('..');
  const orders = page.getByText(/1 order is still open or unconfirmed/);
  await expect(orders).toBeVisible();
  await expect(running).toContainText('0');
  fail(true);
  await refresh.click();
  await expect(page.getByText('Instance update failed.', { exact: false })).toBeVisible();
  await expect(page.getByText('Stopped', { exact: true })).toHaveCount(0);
  await expect(page.getByText('Dry run', { exact: true })).toHaveCount(0);
  await expect(page.getByText('Instance status not verified.')).toBeVisible();
  await expect(running).toContainText('Unknown');
  await expect(orders).toHaveCount(0);
  await expect(page.getByText(/Open or unconfirmed at last check: 1/)).toBeVisible();
  await expect(
    page.getByRole('link', { name: 'Orders from this definition', exact: true }),
  ).toHaveAttribute('href', '/orders?origin=' + originId + '&state=all');
  await expect(page.getByRole('link', { name: 'Check orders', exact: true })).toHaveAttribute(
    'href',
    /instance=prior-orders.*tab=orders/,
  );
  await expect(page.getByRole('button', { name: 'Edit settings' })).toBeDisabled();
  fail(false);
  await refresh.click();
  await expect(orders).toBeVisible();
  await expect(running).toContainText('0');
  await expect(page.getByText('Stopped', { exact: true })).toBeVisible();
});

test('TC_037 - revision usage does not call a last-known count running now', async ({
  page,
  request,
  gateway,
}) => {
  const { originId } = await (
    await request.get(gateway.url + '/strategy/instances/prior-orders')
  ).json();
  const fail = await controlReads(page, '/strategies/modules/observer/usage');
  await page.goto(BASE_URL + '/library?usage=observer');
  const dialog = page.getByRole('dialog', { name: 'Revision usage' });
  await dialog.getByRole('checkbox', { name: 'Include stopped instances' }).check();
  const row = dialog.getByRole('row', { name: /prior-orders/ });
  await expect(row).toContainText('Stopped');
  const count = dialog.getByText('Running now', { exact: true }).locator('..');
  const refresh = dialog.getByRole('button', { name: 'Refresh usage' });
  await expect(count).toContainText('0');
  fail(true);
  await refresh.click();
  await expect(dialog.getByText(/Revision usage update failed/)).toBeVisible();
  await expect(count).toContainText('Unknown');
  await expect(row).not.toContainText('Stopped');
  await expect(row).not.toContainText('Dry run');
  await expect(row.getByRole('link', { name: 'prior-orders' })).toBeVisible();
  await expect(row.getByRole('link', { name: 'Orders from this definition' })).toHaveAttribute(
    'href',
    '/orders?origin=' + originId + '&state=all',
  );
  fail(false);
  await refresh.click();
  await expect(count).toContainText('0');
  await expect(row).toContainText('Stopped');
});

for (const [view, query, resource, title, trigger] of [
  ['instances', '/strategy/instances', 'instances', 'No instances yet', 'Refresh instances'],
  ['connections', '/providers', 'providers', 'No providers configured', 'Refresh providers'],
] as const) {
  test('TC_037 - a failed refresh cannot confirm an empty list: ' + view, async ({ page }) => {
    let phase: 'empty' | 'failed' | 'fresh' = 'empty';
    await page.route(
      (url) => url.pathname === query,
      (route) => {
        if (route.request().method() !== 'GET' || phase === 'fresh') return route.fallback();
        return phase === 'empty'
          ? route.fulfill({ headers, json: { [resource]: [] } })
          : route.fulfill({ headers, status: 403, json: { error: 'Read failed' } });
      },
    );
    await page.goto(BASE_URL + '/' + view);
    const empty = page.getByText(title, { exact: true });
    const refresh = page.getByRole('button', { name: trigger });
    await expect(empty).toBeVisible();
    phase = 'failed';
    await refresh.click();
    await expect(page.getByText(/update failed. Showing the last response/)).toBeVisible();
    await expect(empty).toHaveCount(0);
    await expect(
      page.getByText(
        view === 'instances' ? 'Instance status not verified.' : 'Connection status not verified.',
        { exact: true },
      ),
    ).toBeVisible();
    phase = 'fresh';
    await refresh.click();
    await expect(
      page.getByRole('link', {
        name: view === 'instances' ? 'prior-orders' : 'fixture-books',
        exact: true,
      }),
    ).toBeVisible();
  });
}

test('TC_037 - a delayed poll invalidates the displayed state without waiting for a transport error', async ({
  page,
}) => {
  await page.clock.install();
  await page.goto(BASE_URL + '/instances');
  const row = page.getByRole('row', { name: /prior-orders/ });
  await expect(row).toContainText('Stopped');
  const wait = barrier();
  await page.route('**/strategy/instances', async (route) => {
    await wait.ready;
    await route.fallback();
  });
  try {
    await page.clock.fastForward(16000);
    await expect(page.getByText('Stale since', { exact: false }).first()).toBeVisible();
    await expect(row).not.toContainText('Stopped');
    await expect(row.getByText('Unknown', { exact: true })).toBeVisible();
    await expect(row.getByRole('button', { name: 'Start instance prior-orders' })).toBeDisabled();
  } finally {
    wait.release();
  }
  await expect(row).toContainText('Stopped');
  await expect(row.getByRole('button', { name: 'Start instance prior-orders' })).toBeEnabled();
});

test('TC_037 - verify the loaded revision separately from an instance’s saved pin', async ({
  page,
}) => {
  const fail = await controlReads(page, '/strategies/modules/observer');
  await page.goto(BASE_URL + '/instances?instance=prior-orders');
  const loaded = page.getByText('Loaded latest', { exact: true }).locator('..');
  const pinned = page.getByText('Saved hash', { exact: true }).locator('..');
  await expect(pinned).toContainText(/sha256:[0-9a-f]{64}/);
  const hash = (await pinned.innerText()).match(/sha256:([0-9a-f]{64})/)![1];
  await expect(loaded).toContainText(hash.slice(0, 12));
  const refresh = page.getByRole('button', { name: 'Refresh loaded revision' });
  fail(true);
  await refresh.click();
  await expect(loaded).toContainText('Unknown');
  await expect(pinned).toContainText(hash);
  await expect(page.getByText('Stopped', { exact: true })).toBeVisible();
  fail(false);
  await refresh.click();
  await expect(loaded).toContainText(hash.slice(0, 12));
});

test('TC_037 - a successful start invalidates the inactive inventory before the next list read returns', async ({
  page,
  gateway,
}) => {
  const row = page.getByRole('row', { name: /prior-orders/ });
  await page.goto(BASE_URL + '/instances');
  await grant(page, gateway.token);
  await expect(row).toContainText('Stopped');
  await row.getByRole('link', { name: 'prior-orders', exact: true }).click();
  await page.getByRole('button', { name: 'Start instance prior-orders' }).click();
  const review = page.getByRole('dialog', { name: 'Start instance' });
  await expect(review.getByText('Dry run', { exact: true })).toBeVisible();
  await review.getByRole('button', { name: 'Start instance' }).click();
  await expect(review).toBeHidden();
  await expect(page.getByRole('button', { name: 'Stop instance prior-orders' })).toBeVisible();
  const arrival = barrier(),
    held = barrier();
  await page.route('**/strategy/instances', async (route) => {
    arrival.release();
    await held.ready;
    await route.fallback();
  });
  try {
    await page.getByRole('link', { name: 'All instances', exact: true }).click();
    await arrival.ready;
    await expect(page.getByRole('button', { name: 'Refresh instances' })).toBeDisabled();
    await expect(row.getByText('Unknown', { exact: true })).toBeVisible();
    await expect(row).not.toContainText('Stopped');
    await expect(row.getByRole('button', { name: 'Start instance prior-orders' })).toBeDisabled();
    await expect(page.getByText('Last read', { exact: false })).toBeVisible();
  } finally {
    held.release();
  }
  await expect(row).toContainText('Running');
  await expect(row.getByRole('button', { name: 'Stop instance prior-orders' })).toBeEnabled();
});

test('TC_037 - an ordinary inventory poll keeps its usable reading until expiry', async ({
  page,
}) => {
  await page.clock.install();
  await page.goto(BASE_URL + '/instances');
  const row = page.getByRole('row', { name: /prior-orders/ });
  await expect(row).toContainText('Stopped');
  const held = barrier(),
    arrival = barrier();
  await page.route('**/strategy/instances', async (route) => {
    arrival.release();
    await held.ready;
    await route.fallback();
  });
  try {
    await page.clock.fastForward(6000);
    await arrival.ready;
    await expect(page.getByRole('button', { name: 'Refresh instances' })).toBeDisabled();
    await expect(row).toContainText('Stopped');
    await expect(row.getByRole('button', { name: 'Start instance prior-orders' })).toBeEnabled();
  } finally {
    held.release();
  }
  await expect(page.getByRole('button', { name: 'Refresh instances' })).toBeEnabled();
});

test('TC_037 - an expired inventory still lets the operator review a stop using a fresh definition', async ({
  page,
  gateway,
  request,
}) => {
  const id = 'prior-orders';
  const endpoint = '/strategy/instances/' + id;
  const read = async () => await (await request.get(gateway.url + endpoint)).json();
  const item = await read();
  expect(item.strategy.config.dry_run).toBe(true);
  const status = await (await request.get(gateway.url + '/control/revision')).json();
  const start = await request.post(gateway.url + endpoint + '/start', {
    headers: { authorization: 'Bearer ' + gateway.token, 'X-Meltica-Revision': status.revision },
    maxRedirects: 0,
  });
  expect(start.status()).toBe(200);
  expect((await read()).running).toBe(true);
  await page.clock.install();
  await page.goto(BASE_URL + '/instances');
  await grant(page, gateway.token);
  const row = page.getByRole('row', { name: /prior-orders/ });
  await expect(row).toContainText('Running');
  const wait = barrier(),
    pending = barrier();
  let stops = 0;
  page.on('request', (req) => {
    if (req.method() === 'POST' && new URL(req.url()).pathname === endpoint + '/stop') stops++;
  });
  await page.route('**/strategy/instances', async (route) => {
    pending.release();
    await wait.ready;
    await route.fallback();
  });
  try {
    await page.clock.fastForward(16000);
    await pending.ready;
    await expect(row.getByText('Unknown', { exact: true })).toBeVisible();
    await row.getByRole('button', { name: 'Stop instance ' + id }).click();
    const dialog = page.getByRole('dialog', { name: 'Stop instance' });
    await expect(dialog.getByText(item.originId, { exact: true })).toBeVisible();
    await expect(dialog.getByText('Running', { exact: true })).toBeVisible();
    expect(stops).toBe(0);
    const completed = page.waitForResponse(
      (resp) =>
        resp.request().method() === 'POST' && new URL(resp.url()).pathname === endpoint + '/stop',
    );
    await dialog.getByRole('button', { name: 'Stop instance' }).click();
    expect((await completed).status()).toBe(200);
  } finally {
    wait.release();
  }
  await expect(row).toContainText('Stopped');
  expect(stops).toBe(1);
  expect((await read()).running).toBe(false);
});

test('TC_037 - a shrinking usage page retains the exact earlier pins and never calls the revision unused', async ({
  page,
  request,
  gateway,
}) => {
  const endpoint = gateway.url + '/strategy/instances';
  const auth = async () => {
    const { revision } = await (
      await request.get(gateway.url + '/control/revision', { maxRedirects: 0 })
    ).json();
    return {
      headers: { Authorization: 'Bearer ' + gateway.token, 'X-Meltica-Revision': revision },
      maxRedirects: 0,
    };
  };
  for (let i = 0; i < 9; i++) {
    const created = await request.post(endpoint, {
      ...(await auth()),
      data: {
        id: 'pin-' + i,
        strategy: { identifier: 'observer', config: { dry_run: true } },
        scope: { 'fixture-books': { symbols: ['BTC-USDT'] } },
      },
    });
    expect(created.status()).toBe(201);
  }
  await page.goto(BASE_URL + '/library?usage=observer');
  const dialog = page.getByRole('dialog', { name: 'Revision usage' });
  await dialog.getByRole('checkbox', { name: 'Include stopped instances' }).check();
  await dialog.getByRole('combobox', { name: 'Rows' }).selectOption('10');
  await expect(dialog.getByText('1–10 of 11')).toBeVisible();
  // Capture an older successful first page. It must not be reused on return.
  const held = barrier(),
    started = barrier();
  await page.route(
    (url) =>
      url.pathname === '/strategies/modules/observer/usage' &&
      url.searchParams.get('offset') === '0',
    async (route) => {
      const url = new URL(route.request().url());
      const old = await route.fetch({
        url: gateway.url + url.pathname + url.search,
        maxRedirects: 0,
      });
      expect((await old.json()).total).toBe(11);
      started.release();
      await held.ready;
      await route.fulfill({ response: old });
    },
    { times: 1 },
  );
  await dialog.getByRole('button', { name: 'Refresh usage' }).click();
  await started.ready;
  try {
    const next = dialog.getByRole('button', { name: 'Next page' });
    await next.press('Enter');
    await expect(dialog.getByText('11–11 of 11')).toBeVisible();
    await expect(next).toBeFocused();
    const removed = await request.delete(endpoint + '/pin-1', await auth());
    expect(removed.ok()).toBe(true);
    await dialog.getByRole('button', { name: 'Refresh usage' }).click();
    await expect(dialog.getByText('All registered', { exact: true }).locator('..')).toContainText(
      '10',
    );
    await expect(dialog.getByText('This page has no results.')).toBeVisible();
    await expect(dialog.getByText('No matching instances')).toHaveCount(0);
    await expect(dialog.getByText('10–10 of 10')).toHaveCount(0);
    await dialog.getByRole('button', { name: 'First page' }).press('Enter');
    await expect(dialog.getByText('1–10 of 10')).toBeVisible();
  } finally {
    held.release();
  }
  await page.unrouteAll({ behavior: 'wait' });
  await expect(dialog.getByText('1–10 of 10')).toBeVisible();
  await expect(dialog.getByRole('link', { name: 'pin-1', exact: true })).toHaveCount(0);
  await expect(dialog.getByRole('link', { name: 'prior-orders', exact: true })).toBeVisible();
});
