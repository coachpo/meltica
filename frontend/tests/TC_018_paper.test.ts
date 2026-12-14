import { settlingReport, localReport } from '../src/mocks/simulations';
import { barrier } from '../scripts/testing/barrier';
import { test, expect, BASE_URL, grant, waitForPausedRender } from './test-helpers';

test('TC_018 - use a controlled paper stream, inspect rejection, cancel, fill and stop without a gateway order', async ({
  page,
  gateway,
  request,
}) => {
  const journal = async () => {
    const r = await request.get(gateway.url + '/orders', {
      headers: { authorization: 'Bearer ' + gateway.token },
      maxRedirects: 0,
    });
    expect(r.status()).toBe(200);
    return (await r.json()).orders;
  };
  const before = await journal();
  await page.goto(BASE_URL + '/lab?mode=paper&key=okx:SPOT:X-Y&feed=trades');
  await grant(page, gateway.token);
  const revision = page.getByRole('combobox', { name: 'Pinned strategy revision' });
  const version = revision.getByRole('option', { name: /observer .*Latest/ });
  await expect(version).toHaveCount(1);
  await revision.selectOption((await version.getAttribute('value'))!);
  await page.getByRole('button', { name: 'Review simulation' }).click();
  await page.getByRole('button', { name: 'Start paper session' }).click();
  await page.getByText('Simulated order · okx:SPOT:X-Y', { exact: true }).click();
  const send = page.getByRole('button', { name: 'Submit simulated order' });
  await expect(send).toBeEnabled({ timeout: 15000 });
  const duration = page.getByRole('combobox', { name: 'Time in force' });
  await expect(duration.getByRole('option')).toHaveText([
    'GTC · Good till canceled',
    'IOC · Immediate or cancel',
    'FOK · Fill or kill',
  ]);
  const type = page.getByRole('combobox', { name: 'Order type' });
  await duration.selectOption('FOK');
  await type.selectOption('POST_ONLY');
  await expect(duration).toBeDisabled();
  await expect(duration).toHaveValue('GTC');
  await type.selectOption('LIMIT');
  await expect(duration).toBeEnabled();
  await expect(duration).toHaveValue('FOK');
  await duration.selectOption('GTC');
  const price = page.getByRole('textbox', { name: 'Limit price · Y' });
  await page.getByRole('textbox', { name: 'Quantity · X' }).fill('0.2');
  await price.fill('80.005');
  const expiry = page.getByRole('group', { name: 'Local expiry · UTC' });
  await expiry.getByLabel('Date').fill('2026-01-01');
  await send.click();
  await expect(expiry.getByText('Enter a valid UTC time.')).toBeVisible();
  await expect(expiry.getByLabel('Time')).toBeFocused();
  const actions: string[] = [];
  page.on('request', (req) => {
    if (
      req.method() === 'POST' &&
      /^\/simulations\/[^/]+\/orders$/.test(new URL(req.url()).pathname)
    )
      actions.push(req.url());
  });
  await expiry.getByLabel('Date').fill('1970-01-01');
  await expiry.getByLabel('Time').fill('00:00');
  await send.click();
  await expect(expiry.getByText('Enter a valid UTC time.')).toBeVisible();
  expect(actions).toEqual([]);
  await expiry.getByLabel('Time').fill('');
  await expiry.getByLabel('Date').fill('');
  await expect(expiry.getByLabel('Time')).toHaveJSProperty('required', false);
  await send.click();
  await expect(page.getByText('REJECTED', { exact: true })).toBeVisible({ timeout: 10000 });
  await expect(page.getByText('invalid_tick', { exact: true })).toBeVisible();
  await price.fill('80');
  await send.click();
  await expect(page.getByText('ACK', { exact: true })).toBeVisible({ timeout: 10000 });
  await page.getByRole('button', { name: 'View orders' }).click();
  const states = page.getByRole('combobox', { name: 'State', exact: true });
  await states.selectOption('ACK');
  await page.getByRole('button', { name: 'sim-00000002' }).click();
  const order = page.getByRole('dialog', { name: 'sim-00000002' });
  await order.getByRole('button', { name: 'Cancel simulated order' }).click();
  await page.getByRole('button', { name: 'Request cancellation' }).click();
  await expect(order.getByText('CANCELLED', { exact: true })).toBeVisible({ timeout: 10000 });
  await page.keyboard.press('Escape');
  await expect(states).toHaveValue('ACK');
  await expect(page.getByText('No matching simulated orders.')).toBeVisible();
  await states.selectOption('');
  await expect(page.getByRole('button', { name: 'sim-00000002' })).toBeVisible();
  await page.getByRole('tab', { name: 'Timeline' }).click();
  await type.selectOption('MARKET');
  await expect(duration).toBeDisabled();
  await expect(duration).toHaveValue('IOC');
  await send.click();
  await expect(page.getByText('FILLED', { exact: true })).toBeVisible({ timeout: 10000 });
  await expect(page.getByRole('button', { name: 'Next fill' })).toBeEnabled();
  const inspect = page.getByRole('slider', { name: 'Inspect event' });
  await inspect.press('Home');
  const next = page.getByRole('button', { name: 'Next fill' });
  await expect(next).toBeEnabled();
  await next.press('Enter');
  await expect(page.getByRole('group', { name: 'Fills at event' })).toContainText('fill-00000001');
  await expect(inspect).toBeFocused();
  await page.getByRole('button', { name: 'Stop session', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Stop session' })
    .getByRole('button', { name: 'Stop session' })
    .click();
  await expect(page.getByText('stopped', { exact: true })).toBeVisible({ timeout: 10000 });
  await expect(send).toHaveCount(0);
  await page.getByRole('tab', { name: /Fills · 1/ }).click();
  await expect(page.getByText('fill-00000001')).toBeVisible();
  expect(await journal()).toEqual(before);
});

test('TC_018 - warn inside the live stop confirmation when expiry starts settlement', async ({
  page,
}) => {
  await page.clock.install();
  const path = '/simulations/' + settlingReport.header.id;
  let settling = false;
  await page.route(
    (url) => url.pathname === path && url.port === '8880',
    async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      return route.fulfill({
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: {
          ...settlingReport,
          header: { ...settlingReport.header, state: settling ? 'settling' : 'running' },
        },
      });
    },
  );
  await page.goto(BASE_URL + '/lab?run=' + settlingReport.header.id);
  await page.getByRole('button', { name: 'Stop session', exact: true }).click();
  const confirmation = page.getByRole('dialog', { name: 'Stop session' });
  await expect(confirmation).toBeVisible();
  await expect(confirmation).not.toContainText('leaves the simulation unsettled');
  settling = true;
  await page.clock.fastForward(3100);
  await expect(confirmation).toContainText('leaves the simulation unsettled');
  await confirmation.getByRole('button', { name: 'Cancel' }).click();
  await expect(page.getByText('Simulated order', { exact: true })).toHaveCount(0);
});

test('TC_018 - distinguish the last public trade, local valuation and final settlement', async ({
  page,
}) => {
  const { header, instrument, result } = settlingReport;
  const time = header.last! + 60000;
  const balance = {
    ...result.balance,
    position: '0',
    entry: '0',
    free: '1000',
    margin: '0',
    maintenance: '0',
  };
  const path = '/simulations/' + header.id;
  await page.route(
    (url) => url.pathname === path && url.port === '8880',
    async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      return route.fulfill({
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: {
          ...settlingReport,
          instrument: { ...instrument, expires: time, quote: 'USD' },
          header: { ...header, finished: time + 8000, state: 'complete' },
          references: [
            {
              time,
              price: '100.000',
              sequence: String(time),
              received: time + 5000,
              origin: 'fixture',
            },
          ],
          result: {
            ...result,
            balance,
            halted: 'settled',
            account: [...result.account, { time, kind: 'delivery', amount: '0', balance }],
            curve: [
              ...result.curve,
              {
                ...result.curve[1],
                price: undefined,
                volume: undefined,
                kind: 'settlement',
                time,
                sequence: String(time),
                position: '0',
              },
            ],
          },
        },
      });
    },
  );
  await page.goto(BASE_URL + '/lab?run=' + header.id);
  const scope = page.getByRole('group', { name: 'Market data window' });
  await expect(scope).toContainText('Latest public trade: Jan 1, 2026 00:00:00.000 UTC');
  await expect(scope).toContainText('Latest valuation: Jan 1, 2026 00:01:00.000 UTC');
  await expect(page.getByText('Settlement index: 100.000 USD', { exact: true })).toBeVisible();
  await expect(page.getByText('Net settlement: 0 USDT', { exact: true })).toBeVisible();
  await expect(page.getByText('Contract delivery', { exact: true })).toBeVisible();
  const cursor = page.getByRole('slider', { name: 'Inspect event' });
  await cursor.press('End');
  await expect(cursor).toHaveAttribute('aria-valuetext', /Settlement/i);
  await expect(page.locator('[data-value=price]')).toHaveText('Not reported');
  await expect(page.locator('[data-value=volume]')).toHaveText('Not reported');
  await expect(page.locator('[data-value=equity]')).toHaveText('1,000');
  await expect(page.locator('[data-value=pnl]')).toHaveText('0');
  await expect(page.locator('[data-series=equity] circle')).toBeVisible();
  await expect(page.locator('[data-series=price] circle')).toHaveCount(0);
  await cursor.press('ArrowLeft');
  await expect(page.locator('[data-value=price]')).toHaveText('100');
  await expect(page.locator('[data-value=volume]')).toHaveText('1');
  await expect(page.getByRole('group', { name: 'Fills at event' })).toContainText(
    result.fills[0].id,
  );

  await page.getByRole('button', { name: '简体中文' }).click();
  await expect(page.getByText('结算指数: 100.000 USD', { exact: true })).toBeVisible();
  await expect(page.getByText('结算净额: 0 USDT', { exact: true })).toBeVisible();
  await page.getByRole('tab', { name: '账户流水' }).click();
  await page.setViewportSize({ width: 960, height: 620 });
  const event = page.getByRole('button', { name: '交割结算', exact: true });
  await event.press('Enter');
  const movement = page.getByRole('dialog', { name: '交割结算' });
  await expect(movement).toContainText('金额: 0 USDT');
  const body = movement.getByRole('region', { name: '交割结算' });
  await expect(body).toBeVisible();
  await movement.getByRole('button', { name: '关闭对话框' }).focus();
  await page.keyboard.press('Tab');
  await expect(body).toBeFocused();
  await page.keyboard.press('End');
  await expect
    .poll(() =>
      body.evaluate(
        (el) => el.scrollTop > 0 && el.scrollTop + el.clientHeight >= el.scrollHeight - 1,
      ),
    )
    .toBe(true);
  await page.keyboard.press('Escape');
  await expect(event).toBeFocused();
  await page.getByRole('tab', { name: '输入与日志' }).click();
  await expect(page.getByText('最近公开成交', { exact: true })).toBeVisible();
  await expect(page.getByText('最近估值', { exact: true }).last()).toBeVisible();
  const archive = page.getByRole('link', { name: '打开归档' });
  await expect(archive).toHaveAttribute(
    'href',
    '/markets/archive?' +
      new URLSearchParams({
        key: header.key,
        feed: header.feed,
        from: String(header.first),
        to: String(header.last! + 1),
      }),
  );
});

test('TC_018 - distinguish a suspended paper book from public traffic, protect a save and explain a stopped settlement', async ({
  page,
}) => {
  const {
    header: h,
    request: { window },
  } = settlingReport;
  const jobs = '/markets/jobs';
  let saving = false;
  let stops = 0;
  const row = {
    id: h.id,
    kind: 'paper',
    window,
    started: h.started,
    updated: h.started + 500,
    received: 2,
    written: 2,
    pages: 2,
    reconnects: 0,
    repairs: 0,
    gaps: [],
  };
  await page.route(
    (url) => url.pathname.startsWith(jobs),
    async (route) => {
      if (route.request().method() === 'DELETE') stops++;
      const current = saving
        ? { ...row, state: 'saving' }
        : { ...row, state: 'suspended', feedState: 'streaming' };
      await route.fulfill({
        headers: { 'Access-Control-Allow-Origin': BASE_URL },
        json: { jobs: [current] },
      });
    },
  );
  await page.goto(BASE_URL + '/markets/archive');
  const list = page.getByRole('table', { name: 'Active tasks' });
  await expect(list.getByText('suspended', { exact: true })).toBeVisible();
  await list.getByRole('button', { name: /Task details/ }).press('Enter');
  const details = page.getByRole('dialog', { name: 'Task details' });
  await expect(details.getByText('Public feed', { exact: true })).toBeVisible();
  await expect(details.getByText('streaming', { exact: true })).toBeVisible();
  await expect(details.getByRole('button', { name: 'Stop session', exact: true })).toBeEnabled();
  saving = true;
  await expect(details.getByText('saving', { exact: true })).toBeVisible({ timeout: 8000 });
  await expect(details.getByText('streaming', { exact: true })).toHaveCount(0);
  await expect(details.getByRole('button', { name: 'Stop session', exact: true })).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(list.getByRole('button', { name: /Stop session/ })).toHaveCount(0);
  expect(stops).toBe(0);
  const route = '/simulations/' + h.id;
  await page.route(
    (url) => url.pathname === route,
    async (entry) =>
      entry.fulfill({
        headers: { 'Access-Control-Allow-Origin': BASE_URL },
        json: {
          ...settlingReport,
          header: { ...h, state: 'stopped', finished: h.last! + 60000 },
          message:
            'Trading ended before the final settlement value was confirmed. This simulation is unsettled.',
        },
      }),
  );
  await list.getByRole('link', { name: /Simulation report/ }).click();
  await expect(page).toHaveURL(BASE_URL + '/lab?run=' + h.id);
  await expect(page.getByText(/This simulation is unsettled/)).toBeVisible();
  await page.getByRole('button', { name: '简体中文' }).click();
  await page.reload();
  await expect(page.getByText(/本次仿真尚未结算/)).toBeVisible();
  await expect(page.getByRole('button', { name: '结束模拟盘' })).toHaveCount(0);
});

test('TC_018 - keep precise settlement amounts together in the journal and the full ledger', async ({
  page,
}) => {
  const { header: h, result } = localReport;
  const cash = '1000.000441818106416979144';
  const funding = '0.000441818106416979144';
  const balance = {
    ...result.balance,
    cash,
    free: '999.000441818106416979144',
    equity: cash,
    realized: funding,
    pnl: funding,
    funding,
    margin: '1',
  };
  const row = { time: h.last, kind: 'funding', amount: funding, balance };
  await page.route(
    (url) => url.pathname === '/simulations/' + h.id,
    (route) =>
      route.fulfill({
        headers: { 'Access-Control-Allow-Origin': BASE_URL },
        json: {
          ...localReport,
          header: { ...h, equity: cash, pnl: funding },
          result: { ...result, balance, account: [...result.account, row] },
        },
      }),
  );
  await page.goto(BASE_URL + '/lab?run=' + h.id);
  await page.getByRole('tab', { name: 'Account ledger' }).click();
  const table = page.getByRole('table', { name: 'Account ledger' });
  const action = table.getByRole('button', { name: 'Funding settlement', exact: true });
  await expect(action).toBeVisible();
  for (const width of [1440, 1024, 768, 390]) {
    await page.setViewportSize({ width, height: 900 });
    await page.evaluate(() => document.fonts.ready);
    for (const [text, expected] of [
      ['1,000.000441818106416979144', 1],
      [funding, 1],
    ] as const) {
      const values = table.getByText(text, { exact: true });
      await expect(values).toHaveCount(expected);
      const lines = await values.evaluateAll((elements) =>
        elements.map((el) => {
          const r = document.createRange();
          r.selectNodeContents(el);
          return new Set([...r.getClientRects()].map((x) => x.top)).size;
        }),
      );
      expect(lines, 'line counts at ' + width).toEqual(Array(expected).fill(1));
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
  }
  await action.press('Enter');
  const dialog = page.getByRole('dialog', { name: 'Funding settlement' });
  await expect(dialog).toContainText('Amount: ' + funding + ' USDT');
  await expect(dialog.getByText('1,000.000441818106416979144 USDT', { exact: true })).toHaveCount(
    2,
  );
  await page.keyboard.press('Escape');
  await expect(action).toBeFocused();
});

test('TC_018 - a connected but quiet channel is not a trading signal', async ({ page }) => {
  const { header: h, result } = settlingReport;
  const path = '/simulations/' + h.id;
  let finished = false;
  const writes: string[] = [];
  await page.route(
    (url) => url.pathname.startsWith(path),
    async (route) => {
      if (route.request().method() !== 'GET') {
        writes.push(route.request().method());
        return route.abort();
      }
      await route.fulfill({
        headers: { 'Access-Control-Allow-Origin': BASE_URL },
        json: {
          ...settlingReport,
          header: {
            ...h,
            state: finished ? 'failed' : 'waiting',
            feedState: finished ? undefined : 'listening',
            finished: finished ? settlingReport.instrument.expires! + 1 : undefined,
            observations: 0,
            orders: 0,
            fills: 0,
            first: undefined,
            last: undefined,
          },
          message: finished ? 'no observations in this interval' : undefined,
          result: {
            ...result,
            curve: [],
            orders: [],
            fills: [],
            account: [],
            balance: {
              ...result.balance,
              position: '0',
              entry: '0',
              margin: '0',
              maintenance: '0',
              free: result.balance.cash,
            },
          },
        },
      });
    },
  );
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(BASE_URL + '/lab?run=' + h.id);
  await expect(page.getByText('Connected · waiting for trades', { exact: true })).toBeVisible();
  await expect(page.getByText('0 observations', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Inspect chart' })).toHaveCount(0);
  await page.getByText('Simulated order · ' + h.key, { exact: true }).click();
  await expect(page.getByRole('button', { name: 'Submit simulated order' })).toBeDisabled();
  await page.getByRole('button', { name: '简体中文' }).click();
  await expect(page.getByText('已连接，等待新成交', { exact: true })).toBeVisible();
  await expect(page.getByText('0 个数据点', { exact: true })).toBeVisible();
  await page.getByRole('tab', { name: '账户流水' }).click();
  await expect(page.getByText('初始权益: 等待首次估值。', { exact: true })).toBeVisible();
  finished = true;
  await expect(page.getByRole('alert').filter({ hasText: '仿真消息' })).toContainText(
    '此时段没有可用行情。',
  );
  await expect(page.getByText('初始权益: 未提供', { exact: true })).toBeVisible();
  await expect(page.getByText(/等待首次估值/)).toHaveCount(0);
  await expect(page.getByText(/已连接，等待新成交/)).toHaveCount(0);
  await page.getByRole('tab', { name: '输入与日志' }).click();
  const link = page.getByRole('link', { name: '打开归档' });
  await expect(link).toHaveAttribute(
    'href',
    '/markets/archive?' + new URLSearchParams({ key: h.key, feed: h.feed }),
  );

  expect(writes).toEqual([]);
});

test('TC_018 - expire a running paper quote before the next snapshot poll', async ({ page }) => {
  const now = Date.parse('2026-01-01T00:00:00.000Z');
  await page.clock.install({ time: new Date(now - 60000) });
  await page.clock.pauseAt(new Date(now));
  const { header: h, instrument, request } = settlingReport;
  let last = now;
  const poll = barrier();
  let reads = 0;
  let writes = 0;
  const path = '/simulations/' + h.id;
  await page.route(
    (url) => url.pathname.startsWith(path),
    async (route) => {
      if (route.request().method() !== 'GET') {
        writes++;
        return route.abort();
      }
      reads++;
      if (reads === 2) await poll.ready;
      await route.fulfill({
        headers: { 'Access-Control-Allow-Origin': BASE_URL },
        json: {
          ...settlingReport,
          instrument: { ...instrument, expires: now + 3000 },
          request: { ...request, parameters: { ...request.parameters, maxAgeMs: 1000 } },
          header: { ...h, last, state: 'running', feedState: 'streaming' },
          result: {
            ...settlingReport.result,
            curve: settlingReport.result.curve.map((point, i) =>
              i === 1 ? { ...point, time: last } : point,
            ),
            fills: settlingReport.result.fills.map((f) => ({ ...f, time: last })),
          },
        },
      });
    },
  );
  const response = () =>
    page.waitForResponse(
      (r) => new URL(r.url()).pathname === path && r.request().method() === 'GET',
    );
  const first = response();
  await page.goto(BASE_URL + '/lab?run=' + h.id);
  await (await first).finished();
  const panel = page.getByText('Simulated order · ' + h.key, { exact: true });
  await waitForPausedRender(page, () => panel.isVisible());
  await page.clock.runFor(100);
  await panel.click();
  const send = page.getByRole('button', { name: 'Submit simulated order' });
  await expect(send).toBeEnabled();
  await page.clock.fastForward(900);
  await expect(send).toBeEnabled();
  await page.clock.fastForward(1);
  await expect(send).toBeDisabled();
  await expect(page.getByText('stale', { exact: true })).toBeVisible();
  expect(reads).toBe(1);
  await expect(page.getByText('streaming', { exact: true })).toBeVisible();
  last = now + 2500;
  const second = response();
  // Timers queued inside a simulated tick run at least 1 ms later.
  // Deliver the reply only after the tick that issued the poll has ended.
  try {
    await page.clock.fastForward(1500);
    await expect.poll(() => reads).toBe(2);
    await expect(send).toBeDisabled();
  } finally {
    poll.release();
  }
  await (await second).finished();
  await waitForPausedRender(page, () => send.isEnabled());
  await page.clock.runFor(100);
  await expect(send).toBeEnabled();
  expect(reads).toBe(2);
  await page.clock.fastForward(398);
  await expect(send).toBeEnabled();
  await page.clock.fastForward(1);
  await expect(send).toBeDisabled();
  await expect(page.getByText('stale', { exact: true })).toBeVisible();
  expect(reads).toBe(2);
  expect(writes).toBe(0);
});

test('TC_018 - open the consumed trade millisecond, not all local history or later valuations', async ({
  page,
}) => {
  const { header, result } = settlingReport;
  const time = header.last!;
  const path = '/simulations/' + header.id;
  await page.route(
    (url) => url.pathname === path && url.port === '8880',
    async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      await route.fulfill({
        headers: { 'Access-Control-Allow-Origin': BASE_URL },
        json: {
          ...settlingReport,
          header: { ...header, first: time, state: 'stopped', finished: time + 10 },
          result: { ...result, curve: result.curve.map((p) => ({ ...p, time })) },
        },
      });
    },
  );
  await page.goto(BASE_URL + '/lab?run=' + header.id);
  await page.getByRole('tab', { name: 'Inputs and logs' }).click();
  const url = new URL('/markets/archive', BASE_URL);
  url.search = new URLSearchParams({
    key: header.key,
    feed: header.feed,
    from: String(time),
    to: String(time + 1),
  }).toString();
  await page.getByRole('link', { name: 'Open archive' }).click();
  await expect(page).toHaveURL(url.toString());
});
