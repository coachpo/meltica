import { test, expect, BASE_URL, grant } from './test-helpers';

test.use({ loseStartReceipt: true });

test('TC_032 - an unverified activation freezes changes, not other sessions or emergency control', async ({
  page,
  gateway,
  request,
}) => {
  const start = '/strategy/instances/prior-orders/start';
  // Start a different owner before freezing. This fixture uses a closed
  // account reader and has no trading transport.
  const activate = async (path: string, status: number) => {
    const read = await (await request.get(gateway.url + '/control/revision')).json();
    const res = await request.post(gateway.url + path, {
      headers: { Authorization: 'Bearer ' + gateway.token, 'X-Meltica-Revision': read.revision },
      maxRedirects: 0,
    });
    expect(res.status()).toBe(status);
  };
  await activate('/providers/fixture-account/start', 202);
  await expect
    .poll(
      async () =>
        (await (await request.get(gateway.url + '/providers/fixture-account')).json()).running,
    )
    .toBe(true);
  await activate('/strategy/instances/wallet-user/start', 200);
  const actions: string[] = [];
  page.on('request', (req) => {
    const url = new URL(req.url());
    if (url.port === '8880' && !['GET', 'OPTIONS', 'HEAD'].includes(req.method()))
      actions.push(url.pathname);
  });
  await page.goto(BASE_URL + '/instances');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Start instance prior-orders' }).click();
  const confirmation = page.getByRole('dialog', { name: 'Start instance' });
  const submit = confirmation.getByRole('button', { name: 'Start instance' });
  const response = page.waitForResponse(
    (r) => r.request().method() === 'POST' && new URL(r.url()).pathname === start,
  );
  await submit.click();
  expect((await response).status()).toBe(503);
  await expect(confirmation.getByRole('alert')).toContainText('Configuration write unverified');
  await expect(submit).toBeDisabled();
  await confirmation.getByRole('button', { name: 'Cancel' }).click();
  const warning = page
    .getByRole('main')
    .getByRole('alert')
    .filter({ hasText: 'Configuration write unverified' });
  await expect(warning).toContainText('Other sessions can still run');
  await expect(warning).toContainText('Affected instances: prior-orders');
  await expect(page.getByText('Restore outcome unverified', { exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Stop instance wallet-user' })).toBeEnabled();
  await expect(
    page.getByRole('button', { name: 'Verify storage for prior-orders' }),
  ).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Retry stopping prior-orders' })).toHaveCount(0);
  expect(await (await request.get(gateway.url + '/control/revision')).json()).toMatchObject({
    contextState: 'change_unverified',
    uncertainInstances: ['prior-orders'],
  });
  expect((await (await request.get(gateway.url + '/providers/fixture-books')).json()).running).toBe(
    true,
  );
  await page.getByRole('link', { name: 'prior-orders', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'prior-orders' })).toBeVisible();
  await expect(page.getByRole('main')).not.toContainText('Retry stop before starting again.');
  await expect(page.getByRole('main')).toContainText('The restart intent was not verified.');
  await page.getByRole('link', { name: 'Overview', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Strategy operations' })).toBeVisible();
  await expect(page.getByRole('link', { name: /Verify storage for prior-orders/ })).toBeVisible();
  await expect(page.getByRole('main')).not.toContainText('Retry stopping prior-orders');
  await page.getByRole('link', { name: 'Risk limits', exact: true }).click();
  await expect(warning).toBeVisible();
  await expect(page.getByRole('button', { name: 'Edit limits' })).toBeDisabled();
  await page.getByRole('button', { name: 'Stop new orders', exact: true }).click();
  const stop = page.getByRole('dialog', { name: 'Stop new spot orders?' });
  await stop.getByRole('button', { name: 'Stop new orders' }).click();
  await expect(stop).toBeHidden();
  await expect(page.getByRole('button', { name: 'Resume orders' })).toBeDisabled();
  expect((await (await request.get(gateway.url + '/risk/limits')).json()).state.cause).toBe(
    'manual',
  );
  await page
    .getByRole('row', { name: /fixture-account/ })
    .getByRole('button', { name: 'Reconcile' })
    .click();
  const verify = page.getByRole('dialog', { name: 'Review open orders for fixture-account' });
  await expect(verify).toContainText('This check cannot lift a latched halt.');
  await expect(verify).toContainText('running strategies may send new orders immediately');
  await verify.getByRole('button', { name: 'Read order status' }).click();
  await expect(verify).toBeHidden();
  await expect(
    page.getByText('fixture-account · Order records checked: 1', { exact: true }),
  ).toBeVisible();
  await expect(page.getByRole('row', { name: /checked-fixture/ })).toContainText('ACK');
  const orders = await request.get(gateway.url + '/orders', {
    headers: { authorization: 'Bearer ' + gateway.token },
    maxRedirects: 0,
  });
  expect((await orders.json()).orders).toContainEqual(
    expect.objectContaining({
      clientOrderId: 'checked-fixture',
      state: 'ACK',
      strategyInstance: 'wallet-user',
    }),
  );
  await page.getByRole('link', { name: 'Instances', exact: true }).click();
  const manual = page.getByRole('button', { name: 'Stop instance wallet-user' });
  await expect(manual).toBeEnabled();
  await manual.click();
  const stopping = page.getByRole('dialog', { name: 'Stop instance', exact: true });
  await stopping.getByRole('button', { name: 'Stop instance', exact: true }).click();
  await expect(stopping).toBeHidden();
  await expect(page.getByRole('button', { name: 'Start instance wallet-user' })).toBeDisabled();
  expect(
    (await (await request.get(gateway.url + '/strategy/instances/wallet-user')).json()).running,
  ).toBe(false);
  await page.getByRole('link', { name: 'Connections', exact: true }).click();
  await page.getByRole('button', { name: 'Stop provider fixture-account' }).click();
  const disconnect = page.getByRole('dialog', { name: 'Stop provider' });
  await disconnect.getByRole('button', { name: 'Stop provider' }).click();
  await expect(disconnect).toBeHidden();
  expect(
    (await (await request.get(gateway.url + '/providers/fixture-account')).json()).running,
  ).toBe(false);
  await page.getByRole('link', { name: 'Transfers', exact: true }).click();
  await expect(page.getByText('Manual transfers unavailable', { exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'Backup & restore', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Download JSON' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Validate backup' })).toBeDisabled();
  await page.getByRole('button', { name: '简体中文' }).click();
  await page.setViewportSize({ width: 390, height: 844 });
  await page.reload();
  const notice = page
    .getByRole('main')
    .getByRole('alert')
    .filter({ hasText: '配置写入结果尚未核实' });
  await expect(notice).toContainText('涉及的实例：prior-orders');
  await expect(notice).toContainText('仍可运行并接收账户回报');
  await expect(notice).not.toContainText('动态连接和实例已停止');
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  expect(actions).toEqual([
    start,
    '/risk/halt',
    '/risk/reconcile',
    '/strategy/instances/wallet-user/stop',
    '/providers/fixture-account/stop',
  ]);
});
