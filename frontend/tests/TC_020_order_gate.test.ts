import { test, expect, BASE_URL, grant } from './test-helpers';

test('TC_020 - change live limits without releasing a halt, then explicitly resume the same gate', async ({
  page,
  gateway,
  request,
}) => {
  const read = async () => (await request.get(gateway.url + '/risk/limits')).json();
  const before = await read();
  await page.goto(BASE_URL + '/risk');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Stop new orders', exact: true }).press('Enter');
  const halt = page.getByRole('dialog', { name: 'Stop new spot orders?' });
  await halt.getByRole('button', { name: 'Stop new orders' }).click();
  await expect(halt).toBeHidden();
  const admission = page.getByRole('region', { name: 'Order admission' });
  await expect(admission).toBeFocused();
  await expect(page.getByRole('button', { name: 'Resume orders' })).not.toBeFocused();
  const locked = await read();
  expect(locked.state.halted).toBe(true);
  expect(locked.state.cause).toBe('manual');
  await page.getByRole('button', { name: 'Edit limits' }).click();
  const editor = page.getByRole('dialog', { name: 'Edit risk limits' });
  await editor.getByRole('textbox', { name: 'Signal age', exact: true }).fill('1m30s');
  await editor.getByRole('textbox', { name: 'Max position size' }).fill('125');
  await editor.getByRole('button', { name: 'Review changes' }).click();
  const changes = page.getByRole('dialog', { name: 'Review risk changes' });
  await expect(changes.getByText('125', { exact: true })).toBeVisible();
  await changes.getByRole('button', { name: 'Apply limits' }).click();
  await expect(editor).toBeHidden();
  const adjusted = await read();
  expect(adjusted.state.halted).toBe(true);
  expect(adjusted.state.revision).not.toBe(locked.state.revision);
  expect(adjusted.limits.preTrade.maxSignalAge).toBe('1m30s');
  expect(adjusted.limits.maxPositionSize).toBe('125');
  await page.getByRole('button', { name: 'Resume orders' }).press('Enter');
  const resume = page.getByRole('dialog', { name: 'Lift this halt?' });
  await resume.getByRole('button', { name: 'Resume orders' }).click();
  await expect(resume).toBeHidden();
  await expect(admission).toBeFocused();
  await expect(page.getByRole('button', { name: 'Stop new orders' })).not.toBeFocused();
  expect((await read()).state.halted).toBe(false);
  await page.getByRole('button', { name: 'Edit limits' }).click();
  await editor
    .getByRole('textbox', { name: 'Signal age', exact: true })
    .fill(before.limits.preTrade.maxSignalAge);
  await editor
    .getByRole('textbox', { name: 'Max position size' })
    .fill(before.limits.maxPositionSize);
  await editor.getByRole('button', { name: 'Review changes' }).click();
  await changes.getByRole('button', { name: 'Apply limits' }).click();
  await expect(editor).toBeHidden();
  expect((await read()).limits).toEqual(before.limits);
});

test('TC_020 - an old manual halt cannot certify current admission after another operator resumes', async ({
  page,
  gateway,
  request,
}) => {
  await page.goto(BASE_URL + '/risk');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Stop new orders', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Stop new spot orders?' })
    .getByRole('button', { name: 'Stop new orders' })
    .click();
  const confirmed = page.getByText('Live spot orders stopped', { exact: true });
  const blocked = page.getByText(/New orders are blocked/);
  await expect(blocked).toBeVisible();
  await expect(confirmed).toHaveCount(1);
  const { state } = await (await request.get(gateway.url + '/risk/limits')).json();
  const control = await (await request.get(gateway.url + '/control/revision')).json();
  let offline = true;
  await page.route('**/risk/limits', (route) =>
    offline && route.request().method() === 'GET'
      ? route.fulfill({
          status: 403,
          headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
          json: { error: 'Access denied' },
        })
      : route.fallback(),
  );
  const result = await request.post(gateway.url + '/risk/resume', {
    headers: { Authorization: 'Bearer ' + gateway.token, 'X-Meltica-Revision': control.revision },
    data: { confirm: true, revision: state.revision },
    maxRedirects: 0,
  });
  expect(result.status()).toBe(200);
  expect((await result.json()).halted).toBe(false);
  const refresh = page.getByRole('button', { name: 'Refresh data' });
  await refresh.click();
  await expect(page.getByText('Unknown', { exact: true })).toBeVisible();
  await expect(blocked).toHaveCount(0);
  await expect(confirmed).toHaveCount(0);
  await expect(
    page.getByText('Current admission is unverified. The figures below are from the last check.', {
      exact: true,
    }),
  ).toBeVisible();
  await expect(page.getByText('Manual halt', { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Edit limits' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Resume orders' })).toBeDisabled();
  const stop = page.getByRole('button', { name: 'Stop new orders', exact: true });
  await expect(stop).toBeEnabled();
  await stop.click();
  await page.keyboard.press('Escape');
  offline = false;
  await refresh.click();
  await expect(page.getByText('No active halt')).toBeVisible();
  await expect(confirmed).toHaveCount(0);
  await expect(page.getByText('Manual halt', { exact: true })).toHaveCount(0);
});

test('TC_020 - a missing halt receipt requires a fresh check and never resends', async ({
  page,
  gateway,
  request,
}) => {
  await page.goto(BASE_URL + '/risk');
  await grant(page, gateway.token);
  let sent = 0;
  await page.route('**/risk/halt', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    sent++;
    const response = await route.fetch({ url: gateway.url + '/risk/halt', maxRedirects: 0 });
    expect(response.status()).toBe(200);
    return route.abort();
  });
  await page.getByRole('button', { name: 'Stop new orders', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Stop new spot orders?' });
  const send = dialog.getByRole('button', { name: 'Stop new orders' });
  await send.click();
  await expect(dialog.getByText('Action not confirmed')).toBeVisible();
  await expect(send).toBeDisabled();
  await page.keyboard.press('Escape');
  await expect(page.getByText('Manual halt', { exact: true })).toBeVisible();
  await expect(page.getByText('Live spot orders stopped', { exact: true })).toHaveCount(0);
  expect(sent).toBe(1);
  expect((await (await request.get(gateway.url + '/risk/limits')).json()).state.halted).toBe(true);
});

test('TC_020 - an unavailable first read cannot remove the authenticated emergency stop', async ({
  page,
  gateway,
  request,
}) => {
  let failing = true,
    sent = 0;
  await page.route('**/risk/limits', (route) =>
    failing && route.request().method() === 'GET'
      ? route.fulfill({
          status: 403,
          headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
          json: { error: 'Access denied' },
        })
      : route.fallback(),
  );
  page.on('request', (req) => {
    if (req.method() === 'POST' && new URL(req.url()).pathname === '/risk/halt') sent++;
  });
  await page.goto(BASE_URL + '/risk');
  await expect(page.getByText('Risk controls unavailable')).toBeVisible();
  const stop = page.getByRole('button', { name: 'Stop new orders', exact: true });
  const resume = page.getByRole('button', { name: 'Resume orders', exact: true });
  await expect(resume).toHaveCount(0);
  await expect(stop).toBeEnabled();
  await stop.click();
  const dialog = page.getByRole('dialog', { name: 'Stop new spot orders?' });
  const send = dialog.getByRole('button', { name: 'Stop new orders' });
  await expect(send).toBeDisabled();
  await page.keyboard.press('Escape');
  expect(sent).toBe(0);
  await grant(page, gateway.token);
  await stop.click();
  await send.click();
  await expect(dialog).toBeHidden();
  await expect(
    page
      .getByRole('region', { name: 'Notifications' })
      .getByText('Stop request acknowledged', { exact: true }),
  ).toBeVisible();
  await expect(resume).toHaveCount(0);
  expect((await (await request.get(gateway.url + '/risk/limits')).json()).state.halted).toBe(true);
  failing = false;
  await page.getByRole('button', { name: 'Refresh data' }).click();
  await expect(resume).toBeEnabled();
  expect(sent).toBe(1);
});

test('TC_020 - an old limits receipt cannot replace a newer gate decision', async ({
  page,
  gateway,
  request,
}) => {
  const authorization = { Authorization: 'Bearer ' + gateway.token };
  const halt = await request.post(gateway.url + '/risk/halt', {
    headers: authorization,
    data: { confirm: true },
    maxRedirects: 0,
  });
  expect(halt.status()).toBe(200);
  await page.goto(BASE_URL + '/risk');
  await grant(page, gateway.token);
  await expect(page.getByText('Manual halt')).toBeVisible();
  let release!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  let accepted = false,
    reads = 0;
  await page.route('**/risk/limits', async (route) => {
    if (route.request().method() === 'PUT') {
      const receipt = await route.fetch({ url: gateway.url + '/risk/limits', maxRedirects: 0 });
      expect(receipt.status()).toBe(200);
      accepted = true;
      await wait;
      await route.fulfill({ response: receipt });
    } else {
      if (accepted && route.request().method() === 'GET') reads++;
      await route.fallback();
    }
  });
  await page.getByRole('button', { name: 'Edit limits' }).click();
  const edit = page.getByRole('dialog', { name: 'Edit risk limits' });
  await edit.getByRole('textbox', { name: 'Max position size' }).fill('00123.400');
  await edit.getByRole('textbox', { name: 'Signal age', exact: true }).fill('90s');
  await edit.getByRole('button', { name: 'Review changes' }).click();
  await page
    .getByRole('dialog', { name: 'Review risk changes' })
    .getByRole('button', { name: 'Apply limits' })
    .click();
  try {
    await expect.poll(() => accepted).toBe(true);
    const { revision } = await (await request.get(gateway.url + '/control/revision')).json();
    const { state, limits } = await (await request.get(gateway.url + '/risk/limits')).json();
    expect(limits.maxPositionSize).toBe('123.4');
    expect(limits.preTrade.maxSignalAge).toBe('1m30s');
    const result = await request.post(gateway.url + '/risk/resume', {
      headers: { ...authorization, 'X-Meltica-Revision': revision },
      data: { confirm: true, revision: state.revision },
      maxRedirects: 0,
    });
    expect(result.status()).toBe(200);
  } finally {
    release();
  }
  await expect(edit).toBeHidden();
  await expect(page.getByText('No active halt')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Stop new orders', exact: true })).toBeEnabled();
  expect(reads).toBeGreaterThan(0);
});

test('TC_020 - a new storage failure supersedes a cached latch even without a revision change', async ({
  page,
  gateway,
  request,
}) => {
  const url = gateway.url + '/risk/limits';
  const halt = await request.post(gateway.url + '/risk/halt', {
    headers: { Authorization: 'Bearer ' + gateway.token },
    data: { confirm: true },
    maxRedirects: 0,
  });
  expect(halt.status()).toBe(200);
  await page.goto(BASE_URL + '/risk');
  await grant(page, gateway.token);
  const snap = await (await request.get(url)).json();
  await expect(page.getByText('Manual halt')).toBeVisible();
  let resumes = 0;
  page.on('request', (req) => {
    if (req.method() === 'POST' && new URL(req.url()).pathname === '/risk/resume') resumes++;
  });
  await page.route('**/risk/limits', (route) =>
    route.request().method() === 'GET'
      ? route.fulfill({
          headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
          json: { ...snap, state: { ...snap.state, cause: 'unavailable' } },
        })
      : route.fallback(),
  );
  await page.getByRole('button', { name: 'Resume orders', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Lift this halt?' });
  await expect(dialog.getByText('Provider versions')).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'Resume orders' })).toBeDisabled();
  await expect(
    dialog.getByText('The halt changed. Close this review and check the new state.'),
  ).toBeVisible();
  expect(resumes).toBe(0);
});

test('TC_020 - an indeterminate limits update cannot reuse its review or promise to undo a write', async ({
  page,
  gateway,
  request,
}) => {
  await page.goto(BASE_URL + '/risk');
  await grant(page, gateway.token);
  let sent = 0;
  await page.route('**/risk/limits', async (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    sent++;
    const response = await route.fetch({ url: gateway.url + '/risk/limits', maxRedirects: 0 });
    expect(response.status()).toBe(200);
    return route.abort();
  });
  await page.getByRole('button', { name: 'Edit limits' }).click();
  const edit = page.getByRole('dialog', { name: 'Edit risk limits' });
  await edit.getByRole('textbox', { name: 'Max position size' }).fill('127');
  const review = edit.getByRole('button', { name: 'Review changes' });
  await review.click();
  const dialog = page.getByRole('dialog', { name: 'Review risk changes' });
  const apply = dialog.getByRole('button', { name: 'Apply limits' });
  await apply.click();
  await expect(dialog.getByText('Action not confirmed')).toBeVisible();
  await expect(apply).toBeDisabled();
  await page.keyboard.press('Escape');
  await expect(review).toBeDisabled();
  await expect(edit.getByRole('textbox', { name: 'Max position size' })).toHaveValue('127');
  await edit.getByRole('button', { name: 'Cancel', exact: true }).click();
  const discard = page.getByRole('dialog', { name: 'Unsaved changes' });
  await expect(
    discard.getByText('Discarding this draft does not undo a change already sent to the gateway.'),
  ).toBeVisible();
  await discard.getByRole('button', { name: 'Discard changes' }).click();
  await expect(edit).toBeHidden();
  expect(
    (await (await request.get(gateway.url + '/risk/limits')).json()).limits.maxPositionSize,
  ).toBe('127');
  expect(sent).toBe(1);
});

test('TC_020 - pending reads cannot keep the last halt current or delay a new emergency stop', async ({
  page,
  gateway,
  request,
}) => {
  const url = gateway.url + '/risk/limits';
  const auth = { Authorization: 'Bearer ' + gateway.token };
  const halt = await request.post(gateway.url + '/risk/halt', {
    headers: auth,
    data: { confirm: true },
    maxRedirects: 0,
  });
  expect(halt.status()).toBe(200);
  const previous = (await halt.json()).revision;
  await page.goto(BASE_URL + '/risk');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Resume orders', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Lift this halt?' });
  const send = dialog.getByRole('button', { name: 'Resume orders' });
  await expect(send).toBeEnabled();
  let release!: () => void,
    reads = 0;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route('**/risk/limits', async (route) => {
    if (route.request().method() === 'GET') {
      reads++;
      await wait;
    }
    await route.fallback();
  });
  const writes: string[] = [];
  page.on('request', (req) => {
    const path = new URL(req.url()).pathname;
    if (req.method() === 'POST' && path.startsWith('/risk/')) writes.push(path);
  });
  try {
    await send.click();
    await expect.poll(() => reads).toBeGreaterThan(0);
    expect((await (await request.get(url)).json()).state.halted).toBe(false);
    await expect(dialog).toBeHidden();
    await page.getByRole('link', { name: 'Overview', exact: true }).click();
    const gate = page.getByRole('link', { name: /Order gate/ });
    await expect(gate).toContainText('Unknown');
    await expect(page.getByText('New orders halted', { exact: true })).toHaveCount(0);
    await gate.click();
    await expect(page).toHaveURL(BASE_URL + '/risk');
    await expect(page.getByRole('heading', { name: 'Order admission' })).toBeVisible();
    await expect(page.getByText('Unknown', { exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Resume orders', exact: true })).toBeDisabled();
    await page.getByRole('button', { name: 'Stop new orders', exact: true }).click();
    const stop = page.getByRole('dialog', { name: 'Stop new spot orders?' });
    await stop.getByRole('button', { name: 'Stop new orders' }).click();
    await expect(stop).toBeHidden();
    const current = await (await request.get(url)).json();
    expect(current.state.cause).toBe('manual');
    expect(current.state.revision).not.toBe(previous);
    await expect(page.getByText('Unknown', { exact: true })).toBeVisible();
  } finally {
    release();
  }
  await expect(page.getByRole('button', { name: 'Resume orders', exact: true })).toBeEnabled();
  expect(writes).toEqual(['/risk/resume', '/risk/halt']);
});
