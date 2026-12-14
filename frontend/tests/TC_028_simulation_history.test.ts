import { randomUUID } from 'node:crypto';
import { barrier } from '../scripts/testing/barrier';
import { test, expect, BASE_URL } from './test-helpers';

test('TC_028 - filter all runs before paging and return to the same selection from a report', async ({
  page,
  gateway,
  request,
}) => {
  const local = async (path: string, input?: unknown) => {
    const response = await request.fetch(gateway.url + path, {
      method: input ? 'POST' : 'GET',
      maxRedirects: 0,
      ...(input ? { data: input, headers: { Authorization: 'Bearer ' + gateway.token } } : {}),
    });
    expect(response.ok(), path + ' ' + response.status()).toBe(true);
    return response.json();
  };
  const submit = async (path: string, input: object) => {
    const { id } = await local(path, input);
    await expect
      .poll(
        async () => {
          const { jobs } = await local('/markets/jobs');
          return jobs.find((job: { id: string }) => job.id === id)?.state;
        },
        { intervals: [50, 100, 200] },
      )
      .toBe('complete');
    return id as string;
  };
  const key = 'okx:SPOT:X-Y';
  const window = { key, feed: '1m', from: Date.UTC(2026, 0, 1), to: Date.UTC(2026, 0, 1, 0, 20) };
  const { observedAt } = await local('/markets/instrument?key=' + encodeURIComponent(key));
  await submit('/markets/history', window);
  const runs: string[] = [];
  for (let n = 0; n < 12; n++) {
    runs.push(
      await submit('/simulations/backtest', {
        window,
        observedAt,
        selector: 'samples',
        seed: n + 1,
        config: { lookback_period: 2, order_size: '0.1', cooldown: '0s' },
        parameters: {
          cash: '1000',
          base: '1',
          makerBps: '1',
          takerBps: '2',
          halfSpreadBps: '1',
          slippageBps: '0',
          participationPct: '20',
          dataLatencyMs: 100,
          orderLatencyMs: 100,
          maxAgeMs: 10000,
          leverage: 1,
          maintenanceBps: '40',
          settlementBps: '0',
        },
      }),
    );
  }
  await page.goto(BASE_URL + '/lab');
  const main = page.getByRole('main');
  const search = main.getByRole('searchbox');
  const state = main.getByRole('combobox', { name: 'State', exact: true });
  await state.selectOption('running');
  await expect(main.getByText('No matching runs.')).toBeVisible();
  await expect(state).toHaveValue('running');
  await state.selectOption('complete');
  await main.getByRole('combobox', { name: 'Source', exact: true }).selectOption('backtest');
  await expect(main.getByText('1–10 of 12')).toBeVisible();
  const started = main.getByRole('columnheader', { name: 'Started' });
  const order = started.getByRole('button');
  let release!: () => void;
  const delayed = new Promise<void>((ready) => {
    release = ready;
  });
  await page.route('**/simulations?*', async (route) => {
    if (new URL(route.request().url()).searchParams.get('sort') === 'started') await delayed;
    await route.fallback();
  });
  await order.focus();
  await order.press('Enter');
  try {
    await expect(
      main.getByText('Updating results. The previous page is still visible.'),
    ).toBeVisible();
    await expect(order).toBeFocused();
  } finally {
    release();
  }
  await expect(main.getByRole('link', { name: new RegExp(runs[0]) })).toBeVisible();
  await expect(started).toHaveAttribute('aria-sort', 'ascending');
  await expect(order).toBeFocused();
  const next = main.getByRole('button', { name: 'Next page' });
  await next.focus();
  await next.press('Enter');
  await expect(main.getByText('11–12 of 12')).toBeVisible();
  await expect(next).toBeDisabled();
  await expect(next).toBeFocused();
  const last = main.getByRole('link', { name: new RegExp(runs[11]) });
  await expect(last).toBeVisible();
  const selection = page.url();
  await last.click();
  await expect(main.getByText(runs[11], { exact: true })).toBeVisible();
  await main.getByRole('link', { name: 'Simulations', exact: true }).click();
  await expect(page).toHaveURL(selection);
  await expect(last).toBeVisible();
  await expect(started).toHaveAttribute('aria-sort', 'ascending');
  await search.fill(runs[0]);
  await search.press('Enter');
  await expect(main.getByText('1–1 of 1')).toBeVisible();
  const first = main.getByRole('link', { name: new RegExp(runs[0]) });
  await first.click();
  await expect(main.getByRole('heading', { name: 'Backtest', exact: true })).toBeVisible();
  await page.goBack();
  await expect(search).toHaveValue(runs[0]);
  await expect(first).toBeVisible();
  await main.getByRole('button', { name: 'Clear filters' }).click();
  await expect(main.getByText('1–10 of 12')).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  const mobileSort = main.getByRole('combobox', { name: 'Sort by' });
  await mobileSort.selectOption({ label: 'Run' });
  await main.getByRole('button', { name: 'Sort descending' }).click();
  await expect(page).toHaveURL(/sort=market&direction=desc/);
  await page.reload();
  await expect(mobileSort).toHaveValue('0');
  await expect(main.getByRole('button', { name: 'Sort ascending' })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});

test('TC_028 - a failed history page can go back without losing sort or applying a draft', async ({
  page,
}) => {
  const url = '/lab?source=paper&state=suspended&sort=started&direction=asc&limit=25';
  await page.route(
    (u) => u.pathname === '/simulations' && u.searchParams.get('offset') === '25',
    (route) =>
      route.fulfill({
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        status: 400,
        json: { error: 'No page available' },
      }),
  );
  await page.goto(BASE_URL + url + '&offset=25');
  await expect(page.getByText('No page available')).toBeVisible();
  const draft = page.getByRole('searchbox');
  await draft.fill('unsent');
  await page.getByRole('button', { name: 'Previous page' }).press('Enter');
  await expect(page).toHaveURL(BASE_URL + url);
  await expect(page.getByText('No matching runs.')).toBeVisible();
  await expect(draft).toHaveValue('unsent');
});

test('TC_028 - a pending page can be reversed and an ended session stays out of the running list', async ({
  page,
}) => {
  const start = '/lab?source=paper&state=running';
  const sessions = Array.from({ length: 11 }, (_, i) => ({
    id: randomUUID(),
    mode: 'paper',
    state: 'running',
    key: 'okx:SPOT:X-Y',
    feed: 'trades',
    strategy: 'samples',
    hash: 'sha256:' + '1'.repeat(64),
    tag: '1.0',
    started: Date.UTC(2026, 0, 1) - i * 1000,
    observations: 2,
    orders: 0,
    fills: 0,
    currency: 'Y',
    equity: '1000',
    pnl: '0',
    maxDrawdownPct: '0',
  }));
  const stopped = sessions[0].id;
  const held = barrier(),
    started = barrier();
  let delayed = true;
  await page.route(
    (url) => url.pathname === '/simulations',
    async (route) => {
      const offset = Number(new URL(route.request().url()).searchParams.get('offset'));
      const json = {
        total: sessions.length,
        active: sessions.length,
        runs: sessions.slice(offset, offset + 10),
      };
      if (offset && delayed) {
        delayed = false;
        started.release();
        await held.ready;
      }
      await route.fulfill({
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json,
      });
    },
  );
  await page.goto(BASE_URL + start);
  const first = page.getByRole('link', { name: new RegExp(stopped) });
  const draft = page.getByRole('searchbox');
  await expect(first).toBeVisible();
  await draft.fill('do not submit');
  const next = page.getByRole('button', { name: 'Next page' });
  const previous = page.getByRole('button', { name: 'Previous page' });
  await next.press('Enter');
  try {
    await started.ready;
    await expect(previous).toBeEnabled();
    await previous.press('Enter');
    await expect(page).toHaveURL(BASE_URL + start);
    await expect(first).toBeVisible();
  } finally {
    held.release();
  }
  await expect(draft).toHaveValue('do not submit');
  sessions.shift();
  await next.press('Enter');
  await expect(page.getByText('This page has no results.')).toBeVisible();
  await previous.press('Enter');
  await expect(page.getByText('1–10 of 10')).toBeVisible();
  await expect(first).toHaveCount(0);
  await expect(next).toBeDisabled();
  await expect(draft).toHaveValue('do not submit');

  // A new filter supersedes the pending sort. Only a re-sort of the
  // same selection may continue to display its previous rows.
  await draft.clear();
  const waiting = barrier(),
    filtered = barrier();
  await page.route(
    (u) => u.pathname === '/simulations' && u.searchParams.get('sort') === 'started',
    async (route) => {
      const complete = new URL(route.request().url()).searchParams.get('state') === 'complete';
      if (complete) filtered.release();
      await waiting.ready;
      if (!complete) return route.fallback();
      return route.fulfill({
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: { runs: [], active: 0, total: 0 },
      });
    },
  );
  const sort = page.getByRole('columnheader', { name: 'Started' }).getByRole('button');
  const current = page.getByRole('link', { name: new RegExp(sessions[0].id) });
  await sort.press('Enter');
  try {
    await expect(
      page.getByText('Updating results. The previous page is still visible.'),
    ).toBeVisible();
    await expect(sort).toBeFocused();
    await expect(current).toBeVisible();
    await page.getByRole('combobox', { name: 'State', exact: true }).selectOption('complete');
    await filtered.ready;
    await expect(current).toHaveCount(0);
    await expect(
      page.getByText('Updating results. The previous page is still visible.'),
    ).toHaveCount(0);
  } finally {
    waiting.release();
  }
  await expect(page.getByText('No matching runs.')).toBeVisible();
});
