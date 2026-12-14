import { test, expect, grant, BASE_URL } from './test-helpers';
import type { Page } from '@playwright/test';

async function run(page: Page, action: 'Start' | 'Stop', id: string) {
  const name = action + ' instance';
  await page.getByRole('button', { name: name + ' ' + id, exact: true }).click();
  const confirm = page.getByRole('dialog', { name, exact: true });
  await expect(confirm.getByText('Dry run', { exact: true })).toBeVisible();
  await confirm.getByRole('button', { name, exact: true }).click();
  await expect(confirm).toBeHidden();
  await expect(
    page.getByRole('button', { name: (action === 'Start' ? 'Stop' : 'Start') + ' instance ' + id }),
  ).toBeVisible();
}

test('TC_019 - active replacement leaves the old order in the journal and the new instance stopped', async ({
  page,
  gateway,
  request,
}) => {
  const id = 'prior-orders';
  const snapshot = async () => {
    const read = await request.get(gateway.url + '/strategy/instances/' + id);
    expect(read.status()).toBe(200);
    return read.json();
  };
  await page.goto(BASE_URL + '/instances');
  await grant(page, gateway.token);
  await page.getByRole('link', { name: id, exact: true }).click();
  const original = await snapshot();
  expect(original.openOrders).toBe(1);
  await run(page, 'Start', id);
  const edit = page.getByRole('button', { name: 'Edit settings' });
  const form = page.getByRole('dialog', { name: 'Edit instance' });
  const review = page.getByRole('dialog', { name: 'Review instance' });
  await edit.click();
  await form.getByRole('tab', { name: 'Guided form' }).click();
  await form.getByRole('textbox', { name: 'Log prefix' }).fill('dry review');
  await form.getByRole('button', { name: 'Review instance' }).click();
  await expect(review.getByText(/Saving restarts the running strategy/)).toBeVisible();
  await review.getByRole('button', { name: 'Save settings' }).click();
  await expect(form).toBeHidden();
  expect(await snapshot()).toMatchObject({
    originId: original.originId,
    openOrders: 1,
    running: true,
  });
  await edit.click();
  await form.getByRole('tab', { name: 'Guided form' }).click();
  await form.getByRole('combobox', { name: 'Strategy', exact: true }).selectOption('meter');
  await form.getByRole('checkbox', { name: 'ETH-USDT' }).check();
  await form.getByRole('button', { name: 'Review instance' }).click();
  await expect(review.getByText(original.originId)).toBeVisible();
  await expect(review.getByText('New order origin')).toBeVisible();
  await expect(review.getByText(/start the replacement separately/)).toBeVisible();
  await review.getByRole('button', { name: 'Stop and replace' }).click();
  await expect(form).toBeHidden();
  await expect(page.getByRole('button', { name: 'Start instance ' + id })).toBeVisible();
  const replacement = await snapshot();
  expect(replacement.originId).not.toBe(original.originId);
  expect(replacement).toMatchObject({
    running: false,
    openOrders: 0,
    strategy: { identifier: 'meter' },
    scope: { 'fixture-books': { symbols: ['BTC-USDT', 'ETH-USDT'] } },
  });
  await page.getByRole('tab', { name: 'Orders', exact: true }).click();
  await expect(page.getByText('No matching orders')).toBeVisible();
  await page.getByRole('tab', { name: 'Executions' }).click();
  await expect(page.getByText('No executions recorded')).toBeVisible();
  await run(page, 'Start', id);
  await run(page, 'Stop', id);
  await page.getByRole('button', { name: 'Delete instance' }).click();
  await page
    .getByRole('dialog', { name: 'Delete instance' })
    .getByRole('button', { name: 'Delete instance' })
    .click();
  await expect(page.getByRole('heading', { name: 'Strategy instances' })).toBeVisible();
  await page.getByRole('button', { name: 'Create instance' }).click();
  const create = page.getByRole('dialog', { name: 'Create strategy instance' });
  await create.getByRole('textbox', { name: 'Instance ID' }).fill(id);
  await create.getByRole('combobox', { name: 'Strategy', exact: true }).selectOption('observer');
  await create.getByRole('checkbox', { name: /fixture-books/ }).check();
  await create.getByRole('checkbox', { name: 'BTC-USDT' }).check();
  await create.getByRole('button', { name: 'Review instance' }).click();
  await review.getByRole('button', { name: 'Create instance', exact: true }).click();
  await expect(page.getByRole('heading', { name: id })).toBeVisible();
  const again = await snapshot();
  expect([original.originId, replacement.originId]).not.toContain(again.originId);
  expect(again).toMatchObject({ running: false, openOrders: 0 });
  await page.getByRole('link', { name: 'Order journal', exact: true }).click();
  await page.getByRole('combobox', { name: 'Origin status' }).selectOption('true');
  await page.getByRole('button', { name: 'BTC-USDT', exact: true }).click();
  const modal = page.getByRole('dialog');
  await expect(modal.getByText('pending-fixture')).toBeVisible();
  await expect(modal.getByText(original.originId)).toBeVisible();
  await expect(modal.getByText(/Late executions update exposure/)).toBeVisible();
  expect((await (await request.get(gateway.url + '/risk/limits')).json()).state.reservations).toBe(
    1,
  );
});

test('TC_019 - preserve provider identity across order and execution filters', async ({
  page,
  gateway,
  request,
}) => {
  const names = ['Desk A', 'Desk  A'];
  const auth = { Authorization: 'Bearer ' + gateway.token };
  for (const name of names) {
    const r = await request.post(gateway.url + '/providers', {
      maxRedirects: 0,
      headers: auth,
      data: { name, adapter: { identifier: 'binance', config: {} }, enabled: false },
    });
    expect(r.status()).toBe(202);
  }
  const { revision } = await (await request.get(gateway.url + '/control/revision')).json();
  const id = 'distinct-names';
  const create = await request.post(gateway.url + '/strategy/instances', {
    maxRedirects: 0,
    headers: { ...auth, 'X-Meltica-Revision': revision },
    data: {
      id,
      strategy: { identifier: 'observer', config: { dry_run: true } },
      scope: Object.fromEntries(names.map((name) => [name, { symbols: ['BTC-USDT'] }])),
    },
  });
  expect(create.status()).toBe(201);
  expect((await create.json()).providers.sort()).toEqual([...names].sort());
  await page.goto(BASE_URL + '/instances?instance=' + id);
  for (const tab of ['Orders', 'Executions']) {
    await page.getByRole('tab', { name: tab, exact: true }).click();
    const panel = page.getByRole('tabpanel', { name: tab, exact: true });
    await expect(panel.getByRole('heading', { name: 'Recent ' + tab.toLowerCase() })).toBeVisible();
    const filter = panel.getByRole('combobox', { name: 'Provider', exact: true });
    const options = filter.getByRole('option');
    await expect(options).toHaveCount(3);
    const displayed = await options.evaluateAll((nodes) =>
      nodes.map((el) => (el as HTMLOptionElement).label),
    );
    const values = await options.evaluateAll((nodes) =>
      nodes.map((el) => (el as HTMLOptionElement).value),
    );
    expect(values.slice(1).sort()).toEqual([...names].sort());
    expect(displayed[1]).not.toBe(displayed[2]);
    for (const name of names) {
      const loaded = page.waitForResponse((resp) => {
        const url = new URL(resp.url());
        return (
          url.pathname === '/strategy/instances/' + id + '/' + tab.toLowerCase() &&
          url.searchParams.get('provider') === name
        );
      });
      await filter.selectOption(name);
      await expect(filter).toHaveValue(name);
      expect((await loaded).status()).toBe(200);
    }
  }
});

test('TC_019 - keep order filters, the displayed row count and origin navigation consistent', async ({
  page,
  gateway,
}) => {
  await page.goto(BASE_URL + '/orders?state=all&limit=20&offset=1&q=pending-fixture');
  await grant(page, gateway.token);
  const rows = page.getByRole('combobox', { name: 'Rows', exact: true });
  await expect(rows).toHaveValue('20');
  await expect(page.getByText('This page has no results.')).toBeVisible();
  await expect(page.getByText('No gateway orders match these filters.')).toHaveCount(0);
  const previous = page.getByRole('button', { name: 'Previous page' });
  await previous.press('Enter');
  await expect(page.getByText('Showing 1–1')).toBeVisible();
  await expect(previous).toBeFocused();
  await page.getByRole('button', { name: 'BTC-USDT', exact: true }).click();
  await page.getByRole('button', { name: 'Filter this origin' }).click();
  await expect(page.getByRole('button', { name: 'Clear origin filter' })).toBeVisible();
  await expect(page.getByRole('searchbox')).toHaveValue('');
  await expect(page.getByRole('button', { name: 'BTC-USDT', exact: true })).toBeVisible();
  const url = new URL(page.url());
  expect(url.searchParams.get('limit')).toBe('20');
  expect(url.searchParams.has('q')).toBe(false);
  await page.goto(BASE_URL + '/orders?state=ack&limit=201');
  await grant(page, gateway.token);
  await expect(page.getByText('Invalid order journal link', { exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'Open unfiltered journal' }).click();
  await expect(page.getByRole('combobox', { name: 'Order state' })).toHaveValue('all');
  await expect(page.getByRole('button', { name: 'BTC-USDT', exact: true })).toBeVisible();
});

test('TC_019 - an inconsistent start receipt cannot certify a start or send it again', async ({
  page,
  gateway,
  request,
}) => {
  const id = 'prior-orders';
  const path = '/strategy/instances/' + id;
  await page.goto(BASE_URL + '/instances');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Start instance ' + id }).click();
  const dlg = page.getByRole('dialog', { name: 'Start instance' });
  const submit = dlg.getByRole('button', { name: 'Start instance' });
  let sent = 0;
  await page.route('**' + path + '/start', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    sent++;
    const response = await route.fetch({ url: gateway.url + path + '/start', maxRedirects: 0 });
    expect(response.status()).toBe(200);
    expect(await response.json()).toEqual({ id, status: 'ok', action: 'start' });
    await route.fulfill({ response, json: { id, status: 'ok', action: 'stop' } });
  });
  await submit.click();
  await expect(dlg.getByText('Action not confirmed', { exact: true })).toBeVisible();
  await expect(submit).toBeDisabled();
  await expect(page.getByText('Instance started', { exact: true })).toHaveCount(0);
  await dlg.getByRole('button', { name: 'Cancel' }).click();
  await expect(page.getByRole('button', { name: 'Stop instance ' + id })).toBeEnabled();
  expect((await (await request.get(gateway.url + path)).json()).running).toBe(true);
  expect(sent).toBe(1);
});

test('TC_019 - a different instance returned for the requested ID never authorizes a start', async ({
  page,
  gateway,
}) => {
  const id = 'prior-orders';
  await page.goto(BASE_URL + '/instances');
  await grant(page, gateway.token);
  let sent = 0;
  page.on('request', (req) => {
    if (req.method() === 'POST' && new URL(req.url()).pathname.endsWith('/start')) sent++;
  });
  await page.route('**/strategy/instances/' + id, async (route) => {
    if (route.request().method() !== 'GET') return route.fallback();
    return route.continue({ url: gateway.url + '/strategy/instances/wallet-user' });
  });
  await page.getByRole('button', { name: 'Start instance ' + id }).click();
  const dlg = page.getByRole('dialog', { name: 'Start instance' });
  await expect(dlg).toContainText('Cannot verify the current instance.');
  await expect(dlg.getByRole('button', { name: 'Start instance' })).toBeDisabled();
  await expect(dlg).not.toContainText('fixture-account');
  expect(sent).toBe(0);
});

test('TC_019 - a mismatched update receipt retains the original edited draft without following another instance', async ({
  page,
  gateway,
  request,
}) => {
  const id = 'prior-orders';
  const path = '/strategy/instances/' + id;
  await page.goto(BASE_URL + '/instances?instance=' + id);
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Edit settings' }).click();
  const form = page.getByRole('dialog', { name: 'Edit instance' });
  await form.getByRole('tab', { name: 'Guided form' }).click();
  await form.getByRole('textbox', { name: 'Log prefix' }).fill('pending review');
  await form.getByRole('button', { name: 'Review instance' }).click();
  const dlg = page.getByRole('dialog', { name: 'Review instance' });
  const submit = dlg.getByRole('button', { name: 'Save settings' });
  let sent = 0;
  await page.route('**' + path, async (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    sent++;
    const response = await route.fetch({ url: gateway.url + path, maxRedirects: 0 });
    expect(response.status()).toBe(200);
    const item = await response.json();
    expect(item.strategy.config.logger_prefix).toBe('pending review');
    await route.fulfill({ response, json: { ...item, id: 'wallet-user' } });
  });
  await submit.click();
  await expect(dlg.getByText('Action not confirmed', { exact: true })).toBeVisible();
  await expect(submit).toBeDisabled();
  await dlg.getByRole('button', { name: 'Cancel' }).click();
  await expect(form.getByRole('textbox', { name: 'Log prefix' })).toHaveValue('pending review');
  await expect(form.getByText('Action not confirmed', { exact: true })).toBeVisible();
  await expect(form.getByRole('button', { name: 'Review instance' })).toBeDisabled();
  await expect(page).toHaveURL(BASE_URL + '/instances?instance=' + id);
  expect((await (await request.get(gateway.url + path)).json()).strategy.config.logger_prefix).toBe(
    'pending review',
  );
  expect(sent).toBe(1);
});

test('TC_019 - a delayed creation receipt cannot take over a new editor or discard its draft', async ({
  page,
  gateway,
  request,
}) => {
  await page.goto(BASE_URL + '/connections');
  await grant(page, gateway.token);
  const instances = page.getByRole('link', { name: 'Instances', exact: true });
  await instances.click();
  await page.getByRole('button', { name: 'Create instance', exact: true }).click();
  const form = page.getByRole('dialog', { name: 'Create strategy instance' });
  const name = form.getByRole('textbox', { name: 'Instance ID' });
  await name.fill('reviewed-first');
  await form.getByRole('combobox', { name: 'Strategy', exact: true }).selectOption('observer');
  await form.getByRole('checkbox', { name: /fixture-books/ }).check();
  await form.getByRole('checkbox', { name: 'BTC-USDT' }).check();
  await form.getByRole('button', { name: 'Review instance' }).click();
  const receipt = page.getByRole('dialog', { name: 'Review instance' });
  let release!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  let saved = 0;
  await page.route('**/strategy/instances', async (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    const response = await route.fetch({
      url: gateway.url + '/strategy/instances',
      maxRedirects: 0,
    });
    expect(response.status()).toBe(201);
    expect((await response.json()).id).toBe('reviewed-first');
    saved++;
    await wait;
    await route.fulfill({ response });
  });
  try {
    await receipt.getByRole('button', { name: 'Create instance', exact: true }).click();
    await expect.poll(() => saved).toBe(1);
    await page.goBack();
    await expect(page.getByRole('heading', { name: 'Connections' })).toBeVisible();
    await instances.click();
    await expect(name).toHaveValue('reviewed-first');
    await name.fill('newer-draft');
    // A second editor owns focus; toasts wait until all modals close.
    // Wait for the accepted write AND its post-write list read.
    const [ack, list] = ['POST', 'GET'].map((method) =>
      page.waitForResponse(
        (r) =>
          new URL(r.url()).pathname === '/strategy/instances' && r.request().method() === method,
      ),
    );
    release();
    expect((await ack).status()).toBe(201);
    expect((await (await list).json()).instances).toContainEqual(
      expect.objectContaining({ id: 'reviewed-first', running: false }),
    );
    await page.waitForLoadState('networkidle');
  } finally {
    release();
  }
  await expect(page.getByRole('region', { name: 'Notifications' })).toHaveCount(0);
  await expect(name).toHaveValue('newer-draft');
  await page.reload();
  await expect(name).toHaveValue('newer-draft');
  await expect(page).toHaveURL(BASE_URL + '/instances');
  expect((await request.get(gateway.url + '/strategy/instances/newer-draft')).status()).toBe(404);
  expect(saved).toBe(1);
});
