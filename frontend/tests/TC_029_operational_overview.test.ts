import { test, expect, BASE_URL, waitForPausedRender } from './test-helpers';

test.use({
  viewport: { width: 390, height: 844 },
  hasTouch: true,
  contextOptions: { reducedMotion: 'reduce' },
});

test('TC_029 - keep the gate, journal and available connections usable while instances are still loading', async ({
  page,
}) => {
  let resume!: () => void;
  const wait = new Promise<void>((resolve) => {
    resume = resolve;
  });
  await page.route('**/strategy/instances', async (route) => {
    await wait;
    await route.fallback();
  });
  const gate = page.getByRole('link', { name: /Order gate/ });
  const journal = page.getByRole('link', { name: /Open reservations/ });
  const refresh = page.getByRole('button', { name: 'Refresh data' });
  try {
    await page.goto(BASE_URL, { waitUntil: 'domcontentloaded' });
    await expect(gate).toBeInViewport();
    await expect(gate).toContainText('No active halt');
    await expect(journal).toBeInViewport();
    await expect(journal).toContainText('1');
    await expect(refresh).toBeDisabled();
    await expect(page.getByRole('link', { name: 'fixture-account', exact: true })).toBeAttached();
    await expect(page.getByText('Running instances', { exact: true }).locator('..')).toContainText(
      'Checking',
    );
  } finally {
    resume();
  }
  await expect(refresh).toBeEnabled();
  await expect(page.getByText('Running instances', { exact: true }).locator('..')).toContainText(
    '2 stopped',
  );
  await expect(page.getByText('Assigned symbols', { exact: true }).locator('..')).toContainText(
    '1',
  );
  await journal.tap();
  await expect(page).toHaveURL(BASE_URL + '/orders');
  await expect(page.getByRole('button', { name: 'Open Access' })).toBeVisible();
  await page.goBack();
  await gate.tap();
  await expect(page).toHaveURL(BASE_URL + '/risk');
  await expect(page.getByRole('heading', { name: 'Order admission' })).toBeVisible();
});

test('TC_029 - an unavailable risk snapshot cannot imply an open gate or zero reservations', async ({
  page,
}) => {
  await page.goto(BASE_URL);
  const gate = page.getByRole('link', { name: /Order gate/ });
  const journal = page.getByRole('link', { name: /Open reservations/ });
  await expect(journal).toContainText('1');
  await expect(gate).toContainText('No active halt');
  let unavailable = true;
  await page.route('**/risk/limits', (route) =>
    unavailable
      ? route.fulfill({
          status: 403,
          headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
          json: { error: 'Access denied' },
        })
      : route.fallback(),
  );
  const refresh = page.getByRole('button', { name: 'Refresh data' });
  await refresh.tap();
  await expect(gate).toContainText('Unknown');
  await expect(journal).toContainText('Unknown');
  await expect(page.getByText(/Partial snapshot/)).toBeVisible();
  await expect(page.getByText('Last read', { exact: false })).toBeVisible();
  await expect(page.getByRole('link', { name: /prior-orders/ })).toBeVisible();
  unavailable = false;
  await refresh.tap();
  await expect(gate).toContainText('No active halt');
  await expect(journal).toContainText('1');
  await expect(page.getByText(/Partial snapshot/)).toHaveCount(0);
});

test('TC_029 - do not report the last successful gate check while automatic retries are pending', async ({
  page,
}) => {
  await page.goto(BASE_URL);
  const gate = page.getByRole('link', { name: /Order gate/ });
  const journal = page.getByRole('link', { name: /Open reservations/ });
  await expect(journal).toContainText('1');
  await expect(gate).toContainText('No active halt');
  let attempts = 0,
    release!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route('**/risk/limits', async (route) => {
    attempts++;
    if (attempts === 1)
      return route.fulfill({
        status: 503,
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: { error: 'limits pending' },
      });
    await wait;
    await route.fallback();
  });
  const refresh = page.getByRole('button', { name: 'Refresh data' });
  try {
    await refresh.tap();
    await expect.poll(() => attempts).toBe(2);
    await expect(refresh).toBeDisabled();
    await expect(gate).toContainText('Unknown');
    await expect(journal).toContainText('Unknown');
    await expect(page.getByText(/Partial snapshot/)).toBeVisible();
  } finally {
    release();
  }
  await expect(refresh).toBeEnabled();
  await expect(gate).toContainText('No active halt');
  await expect(journal).toContainText('1');
});
test('TC_029 - label an expired cached gate as unknown before the next response', async ({
  page,
}) => {
  await page.clock.install();
  await page.goto(BASE_URL);
  const gate = page.getByRole('link', { name: /Order gate/ });
  await expect(gate).toContainText('No active halt');
  await page.getByRole('link', { name: 'View instances' }).tap();
  await expect(page).toHaveURL(BASE_URL + '/instances');
  let release!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route('**/risk/limits', async (route) => {
    await wait;
    await route.fallback();
  });
  try {
    await page.clock.fastForward(31000);
    await page.goBack({ waitUntil: 'domcontentloaded' });
    await expect(gate).toContainText('Unknown');
    await expect(page.getByText('Stale since', { exact: false }).first()).toBeVisible();
  } finally {
    release();
  }
  await expect(gate).toContainText('No active halt');
});

test('TC_029 - a cooldown deadline invalidates the last observation without predicting the next gate', async ({
  page,
  request,
  gateway,
}) => {
  const now = Date.parse('2026-05-04T15:00:00Z');
  await page.clock.install({ time: new Date(now - 60000) });
  await page.clock.pauseAt(new Date(now));
  const snap = await (await request.get(gateway.url + '/risk/limits')).json();
  let reads = 0,
    release!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route('**/risk/limits', async (route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    if (++reads === 1)
      return route.fulfill({
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: {
          ...snap,
          state: {
            ...snap.state,
            halted: true,
            cause: 'cooldown',
            circuitBreakerOpen: true,
            cooldownUntil: new Date(now + 2500).toISOString(),
          },
        },
      });
    await wait;
    await route.fallback();
  });
  const gate = page.getByRole('link', { name: /Order gate/ });
  const status = () =>
    page.waitForResponse(
      (r) => new URL(r.url()).pathname === '/risk/limits' && r.request().method() === 'GET',
    );
  const initial = status();
  await page.goto(BASE_URL);
  await (await initial).finished();
  await waitForPausedRender(page, () => gate.filter({ hasText: 'Circuit open' }).isVisible());
  await page.clock.runFor(100);
  await expect(gate).toContainText('Circuit open');
  const cooldown = page.getByRole('link', { name: /Circuit breaker open/ });
  await expect(cooldown).toContainText('The gateway is blocking new orders.');
  await expect(cooldown).toContainText('Check again when the cooldown ends.');

  try {
    await page.clock.fastForward(2399);
    await expect(gate).toContainText('Circuit open');
    await page.clock.fastForward(1);
    await expect(gate).toContainText('Unknown');
    await expect(
      page.getByText('The gateway is blocking new orders.', { exact: false }),
    ).toHaveCount(0);
    await expect(cooldown).toHaveCount(0);
    await expect(page.getByText('Last check only', { exact: false })).toBeVisible();
    await expect(page.getByRole('link', { name: /Open reservations/ })).toContainText('Unknown');
    await expect.poll(() => reads).toBe(2);
    const final = status();
    release();
    await (await final).finished();
  } finally {
    release();
  }

  await waitForPausedRender(page, () => gate.filter({ hasText: 'No active halt' }).isVisible());
  await page.clock.runFor(100);
  await expect(gate).toContainText('No active halt');
  await expect(page.getByRole('link', { name: /Open reservations/ })).toContainText('1');
  await expect(page.getByText(/Last check only/)).toHaveCount(0);
});

test('TC_029 - distinguish a manual halt and the configured automatic protection, then inspect stored balances', async ({
  page,
  gateway,
  request,
}) => {
  const result = await request.post(gateway.url + '/risk/halt', {
    headers: { authorization: 'Bearer ' + gateway.token },
    maxRedirects: 0,
    data: { confirm: true },
  });
  expect(result.status()).toBe(200);
  const snapshot = await (await request.get(gateway.url + '/risk/limits')).json();
  expect(snapshot.state).toMatchObject({ halted: true, cause: 'manual', breachCount: 0 });
  await page.goto(BASE_URL);
  const alert = page.getByRole('link', { name: /Manual halt/ });
  await expect(alert).toContainText('Review running strategies and open orders before resuming.');
  await expect(page.getByRole('heading', { name: 'Configured limits' })).toBeVisible();
  await expect(page.getByText('Automatic halt rule', { exact: true }).locator('..')).toContainText(
    'Enabled',
  );
  await expect(page.getByText('Running in live mode', { exact: true }).locator('..')).toContainText(
    'Dry run: 0',
  );
  await page.getByRole('button', { name: '简体中文' }).tap();
  await expect(page.getByRole('link', { name: /手动停单/ })).toContainText(
    '恢复前请核对运行中的策略和未结订单。',
  );
  await expect(page.getByText('实盘运行实例', { exact: true }).locator('..')).toContainText(
    '演练运行：0',
  );
  const history = page.getByRole('link', { name: '余额历史：fixture-books' });
  await expect(history).toBeVisible();
  await page.getByRole('button', { name: 'English' }).tap();
  await page.getByRole('link', { name: 'Balance history: fixture-books' }).tap();
  await expect(page).toHaveURL(BASE_URL + '/connections?provider=fixture-books&tab=balances');
  await expect(
    page.getByText('No private credentials are configured. Balances may show older snapshots.'),
  ).toBeVisible();
  await expect(page.getByText(/They are not current buying power\./)).toBeVisible();
});

test('TC_029 - link to the reported halt cause even with zero breaches or an unreachable cooldown', async ({
  page,
  gateway,
  request,
}) => {
  const snap = await (await request.get(gateway.url + '/risk/limits')).json();
  let cause = 'interrupted';
  await page.route('**/risk/limits', (route) =>
    route.fulfill({
      headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
      json: {
        ...snap,
        limits: { ...snap.limits, circuitBreaker: { enabled: true, threshold: 3, cooldown: '1m' } },
        state: {
          ...snap.state,
          halted: true,
          breachCount: 0,
          cause,
          pendingProjections: cause === 'projecting' ? 1 : 0,
        },
      },
    }),
  );
  for (const [key, title, description] of [
    [
      'interrupted',
      'Interrupted session or account handoff',
      'Reconcile orders and check balances before resuming.',
    ],
    ['automatic', 'Automatic halt', 'Check recorded breaches and exposure limits.'],
    ['unavailable', 'Gate storage unavailable', 'Verify the database'],
    ['projecting', 'Waiting for ledger verification', 'Reconcile 1 pending ledger update.'],
  ] as const) {
    cause = key;
    await page.goto(BASE_URL);
    const event = page.getByRole('link', { name: new RegExp(title) });
    await expect(event).toContainText(description);
    await expect(page.getByText('Recorded breaches', { exact: true }).locator('..')).toContainText(
      '0',
    );
    await expect(page.getByText('Halt takes priority', { exact: true })).toBeVisible();
    await expect(page.getByRole('link', { name: /Order gate/ })).toContainText('New orders halted');
    if (key === 'projecting')
      await expect(event).toContainText('Running strategies may send orders as soon as it clears.');
    if (key === 'interrupted') {
      await event.tap();
      await expect(page).toHaveURL(BASE_URL + '/risk');
      await expect(page.getByRole('heading', { name: 'Order admission' })).toBeVisible();
      await expect(
        page.getByText('Interrupted session or account handoff', { exact: true }),
      ).toBeVisible();
      await expect(
        page.getByText(/Reconcile orders and check balances before resuming\./),
      ).toBeVisible();
    }
  }
});

test('TC_029 - stale rows and an old empty list never claim the current instance state', async ({
  page,
  gateway,
  request,
}) => {
  const actual = await (await request.get(gateway.url + '/strategy/instances')).json();
  type Phase = 'old' | 'failed' | 'empty' | 'current';
  let phase: Phase = 'old';
  await page.route('**/strategy/instances', async (route) => {
    if (phase === 'current') return route.fallback();
    const headers = { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin };
    if (phase === 'failed')
      return route.fulfill({ status: 403, headers, json: { error: 'No fresh read' } });
    return route.fulfill({
      headers,
      json: {
        instances:
          phase === 'empty'
            ? []
            : actual.instances.map((row: { id: string }) => ({
                ...row,
                running: row.id === 'prior-orders',
              })),
      },
    });
  });
  await page.goto(BASE_URL);
  const refresh = page.getByRole('button', { name: 'Refresh data' });
  const row = page.getByRole('link', { name: /prior-orders/ });
  const metric = page.getByText('Running instances', { exact: true }).locator('..');
  await expect(row).toContainText('Running');
  const update = async (next: Phase) => {
    phase = next;
    await refresh.tap();
    await expect(refresh).toBeEnabled();
  };
  await update('failed');
  await expect(metric).toContainText('Unknown');
  await expect(row).toContainText('Unknown');
  await expect(row).not.toContainText('Running');
  await expect(row).not.toContainText('Dry run');
  await update('empty');
  const empty = page.getByRole('heading', { name: 'No strategy instances' });
  await expect(empty).toBeVisible();
  await update('failed');
  await expect(metric).toContainText('Unknown');
  await expect(empty).toHaveCount(0);
  await expect(page.getByText('Instance status not verified.')).toBeVisible();
  await expect(page.getByRole('link', { name: 'View instances' })).toBeVisible();
  await update('current');
  await expect(row).toContainText('Stopped');
  await expect(row).toContainText('Dry run');
  await expect(metric).toContainText('2 stopped');
});

test('TC_029 - explain temporary ledger blocks before order reconciliation even without an unknown order', async ({
  page,
  gateway,
  request,
}) => {
  const snap = await (await request.get(gateway.url + '/risk/limits')).json();
  await page.route('**/risk/limits', (route) =>
    route.fulfill({
      headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
      json: {
        ...snap,
        state: {
          ...snap.state,
          halted: true,
          cause: 'projecting',
          pendingProjections: 1,
          unconfirmed: 0,
        },
      },
    }),
  );
  await page.goto(BASE_URL + '/risk');
  await expect(
    page.getByText('Awaiting confirmation', { exact: true }).locator('..'),
  ).toContainText('0');
  await expect(
    page.getByText('Unconfirmed projections', { exact: true }).locator('..'),
  ).toContainText('1');
  await expect(page.getByText(/This is a temporary ledger block/)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Stop new orders' })).toBeEnabled();
  await expect(page.getByRole('button', { name: 'Resume orders' })).toHaveCount(0);
  await expect(page.getByText(/A read does not resume orders/)).toHaveCount(0);
});
