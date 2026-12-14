import type { Page } from '@playwright/test';
import { barrier } from '../scripts/testing/barrier';
import { test, expect, grant, BASE_URL } from './test-helpers';

async function openPaper(page: Page, token: string) {
  await page.goto(BASE_URL + '/lab?mode=paper&key=okx:SPOT:X-Y&feed=trades');
  await grant(page, token);
  const revision = page.getByRole('combobox', { name: 'Pinned strategy revision' });
  const version = revision.getByRole('option', { name: /observer .*Latest/ });
  await revision.selectOption((await version.getAttribute('value'))!);
  await page.getByRole('button', { name: 'Review simulation' }).click();
}
async function loseReceipt(page: Page, gateway: string, path: string) {
  const accepted: string[] = [];
  await page.route(
    (url) => url.pathname === path,
    async (route) => {
      if (route.request().method() !== 'POST') return route.fallback();
      const response = await route.fetch({ url: gateway + path, maxRedirects: 0 });
      expect(response.status()).toBe(202);
      accepted.push((await response.json()).id);
      await route.fulfill({ response, body: '{"id":' });
    },
  );
  return accepted;
}
async function hideTasks(page: Page) {
  const jobs = '/markets/jobs';
  let online = false;
  await page.route(
    (url) => url.pathname === jobs,
    async (route) => {
      if (online) return route.fallback();
      return route.fulfill({
        status: 200,
        headers: { 'Access-Control-Allow-Origin': BASE_URL },
        json: { jobs: [] },
      });
    },
  );
  return () => {
    online = true;
  };
}

test('TC_031 - recover the exact paper job after losing a successful 202 receipt without another launch', async ({
  page,
  gateway,
  request,
}) => {
  await openPaper(page, gateway.token);
  const accepted = await loseReceipt(page, gateway.url, '/simulations/paper');
  await page.getByRole('button', { name: 'Start paper session' }).click();
  await expect.poll(() => accepted.length).toBe(1);
  const runs = await (await request.get(gateway.url + '/simulations?mode=paper')).json();
  expect(runs.total).toBe(1);
  expect(runs.runs[0].id).toBe(accepted[0]);
  await expect(page).toHaveURL(BASE_URL + '/lab?run=' + accepted[0]);
  await expect(page.getByRole('button', { name: 'Stop session', exact: true })).toBeVisible();
  await expect(page.getByText('Simulation did not start')).toHaveCount(0);
  expect(accepted).toHaveLength(1);
});

test('TC_031 - an unverified launch cannot be resent from the same review; look it up when the task list returns', async ({
  page,
  gateway,
}) => {
  await openPaper(page, gateway.token);
  const accepted = await loseReceipt(page, gateway.url, '/simulations/paper');
  const restore = await hideTasks(page);
  const submit = page.getByRole('button', { name: 'Start paper session' });
  await submit.click();
  const dialog = page.getByRole('dialog', { name: 'Start a paper session?' });
  await expect(dialog.getByText('Task start not confirmed', { exact: true })).toBeVisible();
  await expect(submit).toBeDisabled();
  const find = dialog.getByRole('button', { name: 'Find original task' });
  await find.click();
  await expect(dialog.getByText(/Not found in recent tasks/)).toBeVisible();
  await expect(submit).toBeDisabled();
  restore();
  await find.press('Enter');
  const original = dialog.getByRole('link', { name: 'Task ID: ' + accepted[0] });
  await expect(original).toBeVisible();
  await expect(original).toBeFocused();
  await expect(dialog.getByText('Task start not confirmed', { exact: true })).toHaveCount(0);
  await original.click();
  await expect(page).toHaveURL(BASE_URL + '/lab?run=' + accepted[0]);
  await expect(page.getByRole('button', { name: 'Stop session', exact: true })).toBeVisible();
  await expect(page.getByText('Task start not confirmed', { exact: true })).toHaveCount(0);
  expect(accepted).toHaveLength(1);
});

test('TC_031 - recover a recording receipt and avoid resending a simulated order after a lost reply', async ({
  page,
  gateway,
  request,
}) => {
  await page.goto(BASE_URL + '/markets/archive?key=okx:SPOT:X-Y&feed=trades');
  await grant(page, gateway.token);
  const started = await loseReceipt(page, gateway.url, '/markets/record');
  await page.getByRole('button', { name: 'Start recording' }).click();
  const confirm = page.getByRole('dialog', { name: 'Start recording' });
  await confirm.getByRole('button', { name: 'Start recording' }).click();
  await expect(confirm).toBeHidden();
  await expect(page.getByText('streaming', { exact: true }).first()).toBeVisible({
    timeout: 10000,
  });
  expect(started).toHaveLength(1);
  await page.getByRole('button', { name: 'Stop recording', exact: true }).first().click();
  const stop = page.getByRole('dialog', { name: 'Stop recording' });
  await stop.getByRole('button', { name: 'Stop recording' }).click();
  await expect(stop).toBeHidden();
  await openPaper(page, gateway.token);
  await page.getByRole('button', { name: 'Start paper session' }).click();
  await page.getByText('Simulated order · okx:SPOT:X-Y', { exact: true }).click();
  const id = new URL(page.url()).searchParams.get('run');
  const accepted = await loseReceipt(page, gateway.url, '/simulations/' + id + '/orders');
  await page.getByRole('tab', { name: /Orders ·/ }).click();
  const filter = page.getByRole('searchbox', { name: 'Order ID' });
  await filter.fill('not this order');
  await expect(page.getByText('No matching simulated orders.')).toBeVisible();
  const send = page.getByRole('button', { name: 'Submit simulated order' });
  await expect(send).toBeEnabled({ timeout: 10000 });
  await page.getByRole('textbox', { name: 'Quantity · X' }).fill('0.2');
  await page.getByRole('textbox', { name: 'Limit price · Y' }).fill('80');
  await send.click();
  await expect(page.getByRole('main').getByText(/Paper order not confirmed\./)).toBeVisible();
  await expect(send).toBeDisabled();
  await page.getByRole('button', { name: 'View orders' }).click();
  await expect(filter).toHaveValue('');
  await expect(page.getByRole('heading', { name: 'Simulated orders' })).toBeFocused();
  await expect(page.getByRole('button', { name: accepted[0] })).toBeVisible();
  const report = await (await request.get(gateway.url + '/simulations/' + id)).json();
  expect(report.header.orders).toBe(1);
  expect(accepted).toHaveLength(1);
  await page.getByRole('button', { name: 'Prepare a new order' }).click();
  await expect(page.getByRole('textbox', { name: 'Quantity · X' })).toHaveValue('');
});

test('TC_031 - closing the lost recording receipt keeps the original launch and opens that exact task after a reload', async ({
  page,
  gateway,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(BASE_URL + '/markets/archive?key=okx:SPOT:X-Y&feed=trades');
  await grant(page, gateway.token);
  const started = await loseReceipt(page, gateway.url, '/markets/record');
  const restore = await hideTasks(page);
  const start = page.getByRole('button', { name: 'Start recording', exact: true });
  await start.click();
  const confirm = page.getByRole('dialog', { name: 'Start recording' });
  await confirm.getByRole('button', { name: 'Start recording' }).click();
  await expect(confirm.getByText('Task start not confirmed', { exact: true })).toBeVisible();
  expect(started).toHaveLength(1);
  const launch = (await confirm.getByText(/Launch ID:/).innerText()).split(': ')[1];
  expect(launch).toMatch(/^[a-f0-9-]{36}$/);
  await page.keyboard.press('Escape');
  await expect(confirm).toBeHidden();
  await expect(start).toBeDisabled();
  await page.reload();
  await expect(page.getByText(launch, { exact: true })).toBeVisible();
  await expect(start).toBeDisabled();
  restore();
  await page.getByRole('button', { name: 'Find original task' }).press('Enter');
  const link = page.getByRole('link', { name: 'Task ID: ' + started[0] });
  await expect(link).toBeVisible();
  await expect(link).toBeFocused();
  await expect(page.getByText('Task start not confirmed', { exact: true })).toHaveCount(0);
  await link.press('Enter');
  const details = page.getByRole('region', { name: 'Collection task' });
  await expect(details.getByRole('heading', { name: 'Collection task' })).toBeFocused();
  await expect(details.getByText(started[0], { exact: true })).toBeVisible();
  await expect(details.getByText(launch, { exact: true })).toBeVisible();
  await expect(details.getByRole('button', { name: 'Stop recording' })).toBeVisible();
  expect(started).toHaveLength(1);
});

test('TC_031 - archive receipts distinguish unfinished checks, missing proof, known gaps and an empty repair queue', async ({
  page,
}) => {
  const id = '10203040-1020-4000-8000-102030405066';
  const from = Date.UTC(2026, 0, 1);
  const window = { key: 'okx:SPOT:X-Y', feed: 'trades', from, to: from + 60000 };
  const common = {
    id,
    kind: 'history',
    window,
    started: from,
    updated: from + 2000,
    received: 12,
    written: 9,
    pages: 3,
    reconnects: 0,
    repairs: 0,
  };
  const rows = [
    { ...common, state: 'downloading', gaps: null },
    { ...common, state: 'stopped', finished: from + 2000, gaps: null },
    {
      ...common,
      state: 'failed',
      finished: from + 2000,
      gaps: [{ from: from + 1000, to: from + 2000 }],
      message:
        'history: download trades: commit archive page: store market events: trade sequence contradicts event time',
    },
    { ...common, state: 'complete', finished: from + 2000, gaps: [] },
    {
      ...common,
      kind: 'record',
      window: { ...window, from: 0, to: 0 },
      state: 'streaming',
      gaps: [],
    },
    {
      ...common,
      kind: 'record',
      window: { ...window, from: 0, to: 0 },
      state: 'streaming',
      gaps: [{ from, to: from + 5000 }],
    },
  ];
  let selected = 0;
  await page.route(
    (url) => url.pathname === '/markets/jobs',
    (route) =>
      route.fulfill({
        status: 200,
        headers: { 'Access-Control-Allow-Origin': BASE_URL },
        json: { jobs: [rows[selected]] },
      }),
  );
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(BASE_URL + '/markets/archive?task=' + id);
  const details = page.getByRole('region', { name: 'Collection task' });
  await expect(details.getByText('Coverage pending')).toBeVisible();
  await expect(details.getByText('12', { exact: true })).toBeVisible();
  await expect(details.getByText('9', { exact: true })).toBeVisible();
  selected++;
  await page.reload();
  await expect(
    details.getByText('Coverage unknown. Read local data to check for gaps.'),
  ).toBeVisible();
  await page.getByRole('button', { name: '简体中文' }).click();
  const cn = page.getByRole('region', { name: '采集任务详情' });
  await expect(cn.getByText('覆盖情况未知。请读取本地数据核对缺口。')).toBeVisible();
  selected++;
  await page.reload();
  await expect(cn.getByText('未核实区间：1')).toBeVisible();
  await expect(cn.getByText(/成交序号与事件时间冲突/)).toBeVisible();
  await expect(cn.getByText(/Coverage|download trades|store market events/)).toHaveCount(0);
  selected++;
  await page.reload();
  await expect(cn.getByText('核对时未发现缺口')).toBeVisible();
  selected++;
  await page.reload();
  await expect(cn.getByText('暂无待回补区间')).toBeVisible();
  await expect(cn.getByText('核对时未发现缺口')).toHaveCount(0);
  selected++;
  await page.reload();
  await expect(cn.getByText('待回补区间：1')).toBeVisible();
  await expect(
    page.evaluate(() => document.documentElement.scrollWidth - innerWidth),
  ).resolves.toBe(0);
});

test('TC_031 - distinguish repeated downloads, keep the same receipt through completion and name the stop target', async ({
  page,
}) => {
  const from = Date.UTC(2026, 0, 1);
  const id = '12e32c01-792c-4c80-a597-d5766fdb131e';
  const older = '98cff0c9-03d0-41bd-b4ab-4c40c04c0bdb';
  const key = 'okx:SPOT:X-Y';
  const task = {
    id,
    window: { key, feed: '1m', from, to: from + 60000 },
    kind: 'history',
    started: from + 62000,
    updated: from + 63000,
    state: 'downloading',
    pages: 1,
    received: 1,
    written: 1,
    reconnects: 0,
    repairs: 0,
    gaps: null,
  };
  const stopped = {
    ...task,
    id: older,
    state: 'stopped',
    started: from + 60000,
    finished: from + 61000,
    updated: from + 61000,
    gaps: [{ from, to: from + 60000 }],
  };
  let finished = false;
  const requests: string[] = [];
  await page.route(
    (url) => url.pathname.startsWith('/markets/jobs'),
    (route) => {
      if (route.request().method() !== 'GET') requests.push(route.request().method());
      const current = finished
        ? { ...task, state: 'complete', finished: from + 65000, updated: from + 65000, gaps: [] }
        : task;
      return route.fulfill({
        status: 200,
        headers: { 'Access-Control-Allow-Origin': BASE_URL },
        json: { jobs: [current, stopped] },
      });
    },
  );
  await page.goto(BASE_URL + '/markets/archive');
  await page.getByText('Recent tasks · 1', { exact: true }).click();
  const active = page.getByRole('table', { name: 'Active tasks' });
  const recent = page.getByRole('table', { name: 'Recent tasks' });
  await expect(recent.getByRole('rowheader')).toContainText(older.slice(0, 8));
  await expect(active.getByRole('rowheader')).toContainText(id.slice(0, 8));
  const open = active
    .getByRole('button', { name: new RegExp(id.slice(0, 8)) })
    .filter({ hasText: key });
  await open.press('Enter');
  const dialog = page.getByRole('dialog', { name: 'Task details', exact: true });
  await expect(dialog.getByText(id, { exact: true })).toBeVisible();
  await dialog.getByRole('button', { name: 'Stop download', exact: true }).click();
  const confirm = page.getByRole('dialog', { name: 'Stop download', exact: true });
  await expect(confirm).toContainText(key);
  await expect(confirm).toContainText('1 min bars');
  await expect(confirm).toContainText('00:01:02.000 UTC');
  await expect(confirm).toContainText('00:00:00.000 UTC');
  await expect(confirm).toContainText(id);
  await page.keyboard.press('Escape');
  await expect(dialog).toBeVisible();
  finished = true;
  await expect(dialog.getByText('No gaps at last check')).toBeVisible({ timeout: 8000 });
  await expect(dialog.getByRole('button', { name: 'Stop download' })).toHaveCount(0);
  await expect(dialog.getByText(id, { exact: true })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(page.getByRole('region', { name: 'Active tasks' })).toBeFocused();
  await expect(recent.getByRole('rowheader')).toHaveCount(2);
  await expect(recent.getByRole('link', { name: new RegExp(older.slice(0, 8)) })).toHaveCount(1);
  const previous = recent.getByRole('button', { name: new RegExp(older.slice(0, 8)) });
  await page.setViewportSize({ width: 390, height: 844 });
  await previous.press('Enter');
  await expect(dialog.getByText(older, { exact: true })).toBeVisible();
  await expect(dialog.getByText(/when this task ended/)).toBeVisible();
  await expect(dialog.getByRole('rowheader').getByText('Start · inclusive')).toBeVisible();
  await expect(dialog.getByRole('cell').getByText('End · exclusive')).toBeVisible();
  await expect(dialog.getByRole('link', { name: 'View current data' })).toHaveAttribute(
    'href',
    '/markets/archive?key=okx%3ASPOT%3AX-Y&feed=1m&from=' + from + '&to=' + (from + 60000),
  );
  await page.keyboard.press('Escape');
  await expect(previous).toBeFocused();
  expect(requests).toEqual([]);
});

test('TC_031 - a late order check does not take focus back from a newer chart decision', async ({
  page,
  gateway,
}) => {
  await openPaper(page, gateway.token);
  await page.getByRole('button', { name: 'Start paper session' }).click();
  await page.getByText('Simulated order · okx:SPOT:X-Y', { exact: true }).click();
  const id = new URL(page.url()).searchParams.get('run');
  const session = '/simulations/' + id;
  const accepted = await loseReceipt(page, gateway.url, session + '/orders');
  const send = page.getByRole('button', { name: 'Submit simulated order' });
  await expect(send).toBeEnabled({ timeout: 10000 });
  await page.getByRole('textbox', { name: 'Quantity · X' }).fill('0.2');
  await page.getByRole('textbox', { name: 'Limit price · Y' }).fill('80');
  await send.click();
  await expect(page.getByRole('main').getByText(/Paper order not confirmed\./)).toBeVisible();
  await expect(page.getByRole('slider', { name: 'Inspect event' })).toBeEnabled();
  const hold = barrier();
  const arrival = barrier();
  await page.route(
    (url) => url.pathname === session,
    async (route) => {
      if (route.request().method() === 'GET') {
        arrival.release();
        await hold.ready;
      }
      await route.fallback();
    },
  );
  const inspect = page.getByRole('slider', { name: 'Inspect event' });
  try {
    await page.getByRole('button', { name: 'View orders' }).click();
    await arrival.ready;
    await expect(page.getByRole('heading', { name: 'Simulated orders' })).toBeFocused();
    await expect(page.getByText('Checking orders. Showing the previous snapshot.')).toBeVisible();
    await expect(send).toBeDisabled();
    await page.getByRole('tab', { name: 'Account ledger' }).click();
    await page.getByRole('button', { name: 'Inspect chart', exact: true }).click();
    await expect(inspect).toBeFocused();
  } finally {
    hold.release();
  }
  await expect(page.getByRole('button', { name: 'Prepare a new order' })).toBeVisible({
    timeout: 10000,
  });
  await expect(page.getByRole('tab', { name: 'Timeline' })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  await expect(inspect).toBeFocused();
  await expect(send).toBeDisabled();
  await page.getByRole('tab', { name: /Orders ·/ }).click();
  await expect(page.getByRole('button', { name: accepted[0] })).toBeVisible();
  expect(accepted).toHaveLength(1);
});

test('TC_031 - late paper launches remain linked to their exact runs without navigating or repeating either POST', async ({
  page,
  gateway,
  request,
}) => {
  await page.goto(BASE_URL + '/lab');
  await grant(page, gateway.token);
  const ids: string[] = [];
  const launchIDs: string[] = [];
  let release!: () => void;
  const path = '/simulations/paper';
  await page.route(
    (url) => url.pathname === path,
    async (route) => {
      if (route.request().method() !== 'POST') return route.fallback();
      const { ready: wait, release: finish } = barrier();
      release = finish;
      const response = await route.fetch({ url: gateway.url + path, maxRedirects: 0 });
      expect(response.status()).toBe(202);
      const job = await response.json();
      ids.push(job.id);
      launchIDs.push(job.launchId);
      await wait;
      if (ids.length === 1) await route.fulfill({ response });
      else await route.fulfill({ response, body: '{"id":' });
    },
  );
  for (let i = 0; i < 2; i++) {
    await page.getByRole('link', { name: 'New paper session' }).click();
    await page.getByRole('button', { name: 'Choose an instrument' }).click();
    await page.getByRole('button', { name: 'Inspect okx:SPOT:X-Y' }).click();
    const revision = page.getByRole('combobox', { name: 'Pinned strategy revision' });
    const version = revision.getByRole('option', { name: /observer .*Latest/ });
    await revision.selectOption((await version.getAttribute('value'))!);
    await page.getByRole('button', { name: 'Review simulation' }).click();
    try {
      await page.getByRole('button', { name: 'Start paper session' }).click();
      await expect.poll(() => ids.length).toBe(i + 1);
      await page.goBack();
      await expect(page.getByRole('heading', { name: 'Simulations', exact: true })).toBeVisible();
    } finally {
      release?.();
    }
    await expect(page.getByRole('link', { name: 'Task ID: ' + ids[i], exact: true })).toBeVisible();
    await expect(page.getByText(launchIDs[i], { exact: true })).toBeVisible();
    await expect(page).toHaveURL(BASE_URL + '/lab');
    if (i === 0) {
      const stopped = await request.delete(gateway.url + '/markets/jobs/' + ids[i], {
        headers: { authorization: 'Bearer ' + gateway.token },
        maxRedirects: 0,
      });
      expect(stopped.status()).toBe(202);
      await expect
        .poll(
          async () =>
            (await (await request.get(gateway.url + '/simulations/' + ids[0])).json()).header
              .finished,
        )
        .toBeGreaterThan(0);
    }
  }
  expect(new Set(ids).size).toBe(2);
  expect(new Set(launchIDs).size).toBe(2);
  // A reload cannot verify the former tab's result. Look both launches
  // up by their original public tuples before following either link.
  await page.reload();
  for (const launch of launchIDs)
    await expect(page.getByText(launch, { exact: true })).toBeVisible();
  const lookup = page.getByRole('button', { name: 'Find original task' });
  await expect(lookup).toHaveCount(2);
  for (let n = 1; n >= 0; n--) {
    await lookup.first().click();
    await expect(lookup).toHaveCount(n);
  }
  for (const id of ids)
    await expect(page.getByRole('link', { name: 'Task ID: ' + id, exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'Task ID: ' + ids[0], exact: true }).click();
  await expect(page).toHaveURL(BASE_URL + '/lab?run=' + ids[0]);
  await expect(page.getByRole('link', { name: 'Task ID: ' + ids[1], exact: true })).toBeVisible();
  await expect(page.getByText(launchIDs[0], { exact: true })).toHaveCount(0);
  await page.reload();
  await expect(page.getByText(launchIDs[1], { exact: true })).toBeVisible();
  await expect(page.getByText(launchIDs[0], { exact: true })).toHaveCount(0);
  expect(ids).toHaveLength(2);
});

for (const outcome of ['confirmed', 'unknown'] as const) {
  test(
    'TC_031 - ' +
      (outcome === 'confirmed' ? 'a confirmed' : 'an unknown') +
      ' paper order receipt stays attached to its session after leaving the order form',
    async ({ page, gateway, request }) => {
      await openPaper(page, gateway.token);
      await page.getByRole('button', { name: 'Start paper session' }).click();
      const tray = page.getByText('Simulated order · okx:SPOT:X-Y', { exact: true });
      await tray.click();
      const id = new URL(page.url()).searchParams.get('run')!;
      const path = '/simulations/' + id + '/orders';
      const { ready: wait, release } = barrier();
      const accepted: string[] = [];
      await page.route(
        (url) => url.pathname === path,
        async (route) => {
          if (route.request().method() !== 'POST') return route.fallback();
          const response = await route.fetch({ url: gateway.url + path, maxRedirects: 0 });
          expect(response.status()).toBe(202);
          accepted.push((await response.json()).id);
          await wait;
          if (outcome === 'confirmed') await route.fulfill({ response });
          else await route.fulfill({ response, body: '{"id":' });
        },
      );
      const send = page.getByRole('button', { name: 'Submit simulated order' });
      await expect(send).toBeEnabled({ timeout: 10000 });
      const size = page.getByRole('textbox', { name: 'Quantity · X' });
      await size.fill('0.2');
      await page.getByRole('textbox', { name: 'Limit price · Y' }).fill('80');
      try {
        await send.click();
        await expect.poll(() => accepted.length).toBe(1);
        await page
          .getByRole('main')
          .getByRole('link', { name: 'Simulations', exact: true })
          .click();
        await page.getByRole('link', { name: new RegExp('Run ID: ' + id) }).click();
        await expect(tray).toBeVisible();
        await expect(
          page.getByText('Waiting for this simulated order receipt.', { exact: true }),
        ).toBeVisible();
        await expect(page.getByRole('button', { name: 'Submitting…' })).toBeDisabled();
      } finally {
        release();
      }
      if (outcome === 'unknown') {
        const warning = page.getByRole('main').getByText(/Paper order not confirmed\./);
        await expect(warning).toBeVisible();
        await expect(send).toBeDisabled();
        await page.reload();
        await expect(warning).toBeVisible();
        await expect(send).toBeDisabled();
        await grant(page, gateway.token);
        await page.getByRole('button', { name: 'View orders' }).click();
        await expect(page.getByRole('button', { name: accepted[0] })).toBeVisible();
        await page.getByRole('button', { name: 'Prepare a new order' }).click();
        await expect(warning).toHaveCount(0);
        await expect(size).toHaveValue('');
      } else {
        await expect(page.getByRole('main').getByText(accepted[0], { exact: true })).toBeVisible();
        await expect(page.getByRole('main').getByText(/Paper order not confirmed\./)).toHaveCount(
          0,
        );
      }
      await expect(send).toBeEnabled();
      expect(
        (await (await request.get(gateway.url + '/simulations/' + id)).json()).header.orders,
      ).toBe(1);
      expect(accepted).toHaveLength(1);
    },
  );
}

test('TC_031 - check a lost order reply in the final report without enabling a new order', async ({
  page,
  gateway,
  request,
}) => {
  await openPaper(page, gateway.token);
  await page.getByRole('button', { name: 'Start paper session' }).click();
  const tray = page.getByText('Simulated order · okx:SPOT:X-Y', { exact: true });
  await tray.click();
  const id = new URL(page.url()).searchParams.get('run')!;
  const path = '/simulations/' + id;
  const accepted = await loseReceipt(page, gateway.url, path + '/orders');
  const send = page.getByRole('button', { name: 'Submit simulated order' });
  await expect(send).toBeEnabled({ timeout: 10000 });
  await page.getByRole('textbox', { name: 'Quantity · X' }).fill('0.2');
  await page.getByRole('textbox', { name: 'Limit price · Y' }).fill('80');
  await send.click();
  const warning = page.getByRole('main').getByText(/Paper order not confirmed\./);
  await expect(warning).toBeVisible();
  expect(accepted).toHaveLength(1);
  await page.getByRole('main').getByRole('link', { name: 'Simulations', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Simulations', exact: true })).toBeVisible();
  const stopped = await request.delete(gateway.url + '/markets/jobs/' + id, {
    headers: { authorization: 'Bearer ' + gateway.token },
    maxRedirects: 0,
  });
  expect(stopped.status()).toBe(202);
  await expect
    .poll(async () => (await (await request.get(gateway.url + path)).json()).header.finished)
    .toBeGreaterThan(0);
  await page.goto(BASE_URL + '/lab?run=' + id);
  await expect(page.getByRole('tab', { name: 'Orders · 1' })).toBeVisible();
  await expect(tray).toHaveCount(0);
  await expect(warning).toBeVisible();
  await expect(send).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Prepare a new order' })).toHaveCount(0);
  const clear = page.getByRole('button', { name: 'I checked the orders · clear notice' });
  await expect(clear).toHaveCount(0);
  let offline = true;
  await page.route(
    (url) => url.pathname === path,
    (route) =>
      offline
        ? route.fulfill({
            status: 404,
            headers: { 'Access-Control-Allow-Origin': BASE_URL },
            json: { status: 'error', error: 'not available' },
          })
        : route.fallback(),
  );
  const view = page.getByRole('button', { name: 'View orders' });
  await view.click();
  await expect(
    page.getByText('Orders could not be refreshed. Check this session again.'),
  ).toBeVisible();
  await expect(clear).toHaveCount(0);
  await expect(warning).toBeVisible();
  offline = false;
  await view.click();
  await expect(page.getByRole('button', { name: accepted[0] })).toBeVisible();
  await clear.click();
  await expect(warning).toHaveCount(0);
  await page.reload();
  await expect(page.getByRole('tab', { name: 'Orders · 1' })).toBeVisible();
  await expect(warning).toHaveCount(0);
  await expect(send).toHaveCount(0);
  expect(accepted).toHaveLength(1);
});
