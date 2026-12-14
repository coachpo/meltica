import type { Locator, Page, Request } from '@playwright/test';
import { test, expect, grant, BASE_URL } from './test-helpers';

const button = (root: Page | Locator, name: string) =>
  root.getByRole('button', { name, exact: true });
const dialog = (page: Page, name: string) => page.getByRole('dialog', { name, exact: true });

async function visit(page: Page, token: string, workspace: string) {
  await page.goto(BASE_URL + '/');
  await grant(page, token);
  await page.getByRole('banner').getByRole('link', { name: workspace, exact: true }).click();
}

// Take the actual gateway response, but withhold delivery until the
// operator has navigated away. No clocks, cross-site services or retries.
async function leaveDuringRead(
  page: Page,
  url: string,
  trigger: Locator,
  path: string,
  leave: string | (() => Promise<void>),
) {
  let release!: () => void;
  const wait = new Promise<void>((ready) => {
    release = ready;
  });
  const writes: string[] = [];
  let held: Request | undefined;
  page.on('dialog', async (d) => {
    expect(d.type()).toBe('confirm');
    await d.accept();
  });
  page.on('request', (req) => {
    const target = new URL(req.url());
    if (target.port === '8880' && ['POST', 'PUT', 'DELETE'].includes(req.method()))
      writes.push(req.method() + ' ' + target.pathname);
  });
  await expect(trigger).toBeEnabled();
  await page.route(
    (u) => u.pathname === path,
    async (route) => {
      const request = route.request();
      if (held || request.method() !== 'GET') return route.fallback();
      const response = await route.fetch({
        url: url + path + new URL(request.url()).search,
        maxRedirects: 0,
      });
      expect(response.ok()).toBe(true);
      held = request;
      await wait;
      await route.fulfill({ response });
    },
  );
  try {
    await trigger.press('Enter');
    await expect.poll(() => !!held).toBe(true);
    expect(writes).toEqual([]);
    if (typeof leave === 'string') {
      await page.goBack();
      await expect(page.getByRole('heading', { name: leave, exact: true })).toBeVisible();
    } else await leave();
    await expect(page.getByRole('dialog')).toHaveCount(0);
  } finally {
    release();
  }
  const response = await held!.response();
  expect(response?.ok()).toBe(true);
  await response!.finished();
  // Let successful preflights finish the same microtask turn and render.
  await page.evaluate(
    () =>
      new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      ),
  );
  await page.waitForLoadState('networkidle');
  expect(writes).toEqual([]);
  return writes;
}

test('TC_036 - the final public provider read cannot clear credentials from a retired review', async ({
  page,
  gateway,
  request,
}) => {
  await visit(page, gateway.token, 'Connections');
  await page.getByRole('link', { name: 'fixture-account', exact: true }).click();
  const edit = button(page, 'Edit settings');
  await edit.click();
  const form = dialog(page, 'Edit provider');
  const clear = form.getByRole('checkbox', {
    name: 'Clear stored credentials before applying these settings',
  });
  await clear.check();
  await button(form, 'Review changes').click();
  const confirmation = dialog(page, 'Replace provider settings');
  const save = button(confirmation, 'Save provider');
  const path = '/providers/fixture-account';
  const current = async () =>
    (await (await request.get(gateway.url + path)).json()).credentialsConfigured;
  const writes = await leaveDuringRead(page, gateway.url, save, path, 'Connections');
  expect(await current()).toBe(true);
  await page.goForward();
  await expect(confirmation).toHaveCount(0);
  await edit.click();
  await expect(clear).not.toBeChecked();
  expect(writes).toEqual([]);
  // A new decision is still possible.
  await clear.check();
  await button(form, 'Review changes').click();
  await save.click();
  await expect(form).toBeHidden();
  expect(await current()).toBe(false);
  expect(writes).toEqual(['PUT ' + path]);
});

test('TC_036 - a provider stop needs the original confirmation until the last read finishes', async ({
  page,
  gateway,
  request,
}) => {
  await visit(page, gateway.token, 'Connections');
  await button(page, 'Stop provider fixture-books').click();
  const path = '/providers/fixture-books';
  await leaveDuringRead(
    page,
    gateway.url,
    button(dialog(page, 'Stop provider'), 'Stop provider'),
    path,
    'Strategy operations',
  );
  expect((await (await request.get(gateway.url + path)).json()).running).toBe(true);
});

test('TC_036 - an instance cannot start after leaving during its final dependency reads', async ({
  page,
  gateway,
  request,
}) => {
  await visit(page, gateway.token, 'Instances');
  await button(page, 'Start instance prior-orders').click();
  await leaveDuringRead(
    page,
    gateway.url,
    button(dialog(page, 'Start instance'), 'Start instance'),
    '/providers',
    'Strategy operations',
  );
  expect(
    (await (await request.get(gateway.url + '/strategy/instances/prior-orders')).json()).running,
  ).toBe(false);
});

test('TC_036 - editing an instance cannot submit after the definition review closes', async ({
  page,
  gateway,
  request,
}) => {
  await visit(page, gateway.token, 'Instances');
  await page.getByRole('link', { name: 'prior-orders', exact: true }).click();
  await button(page, 'Edit settings').click();
  const editor = dialog(page, 'Edit instance');
  await editor.getByRole('tab', { name: 'Guided form' }).click();
  const field = editor.getByRole('textbox', { name: 'Log prefix' });
  await field.fill('untouched settings');
  await button(editor, 'Review instance').click();
  const path = '/strategy/instances/prior-orders';
  const writes = await leaveDuringRead(
    page,
    gateway.url,
    button(dialog(page, 'Review instance'), 'Save settings'),
    path,
    'Strategy instances',
  );
  expect(
    (await (await request.get(gateway.url + path)).json()).strategy.config.logger_prefix,
  ).not.toBe('untouched settings');
  await page.goForward();
  await expect(field).toHaveValue('untouched settings');
  await expect(dialog(page, 'Review instance')).toHaveCount(0);
  expect(writes).toEqual([]);
});

test('TC_036 - leaving the limits review during final verification does not change order admission', async ({
  page,
  gateway,
  request,
}) => {
  await visit(page, gateway.token, 'Risk limits');
  await button(page, 'Edit limits').click();
  const editor = dialog(page, 'Edit risk limits');
  await editor.getByRole('textbox', { name: 'Max position size' }).fill('113');
  await button(editor, 'Review changes').click();
  const path = '/risk/limits';
  await leaveDuringRead(
    page,
    gateway.url,
    button(dialog(page, 'Review risk changes'), 'Apply limits'),
    path,
    'Strategy operations',
  );
  expect((await (await request.get(gateway.url + path)).json()).limits.maxPositionSize).toBe('250');
});

test('TC_036 - leaving a review does not start private order reconciliation', async ({
  page,
  gateway,
  request,
}) => {
  const control = await (await request.get(gateway.url + '/control/revision')).json();
  const path = '/providers/fixture-account';
  const start = await request.post(gateway.url + path + '/start', {
    headers: { authorization: 'Bearer ' + gateway.token, 'X-Meltica-Revision': control.revision },
    maxRedirects: 0,
  });
  expect(start.status()).toBe(202);
  await expect
    .poll(async () => (await (await request.get(gateway.url + path)).json()).running)
    .toBe(true);
  await visit(page, gateway.token, 'Risk limits');
  await button(page.getByRole('row', { name: /fixture-account/ }), 'Reconcile').click();
  await leaveDuringRead(
    page,
    gateway.url,
    button(dialog(page, 'Review open orders for fixture-account'), 'Read order status'),
    path,
    'Strategy operations',
  );
});

test('TC_036 - leaving a backup review does not replace the running context', async ({
  page,
  gateway,
  request,
}) => {
  const path = '/context/backup';
  const current = await (await request.get(gateway.url + path)).json();
  await visit(page, gateway.token, 'Backup & restore');
  await page.getByLabel('Import JSON file').setInputFiles({
    name: 'review.json',
    mimeType: 'application/json',
    buffer: Buffer.from(JSON.stringify({ ...current, lambdas: [] })),
  });
  await expect(page.getByText('Loaded review.json')).toBeVisible();
  await button(page, 'Validate backup').click();
  await button(dialog(page, 'Review context replacement'), 'Review restore').click();
  await leaveDuringRead(
    page,
    gateway.url,
    button(dialog(page, 'Replace gateway context'), 'Replace context'),
    path,
    'Strategy operations',
  );
  expect(await (await request.get(gateway.url + path)).json()).toEqual(current);
  expect((await (await request.get(gateway.url + '/providers/fixture-books')).json()).running).toBe(
    true,
  );
});

test('TC_036 - an abandoned refresh cannot reload the catalog or restart dependent instances', async ({
  page,
  gateway,
}) => {
  await visit(page, gateway.token, 'Strategy library');
  await button(page, 'Refresh runtime').click();
  const setup = dialog(page, 'Refresh runtime');
  await setup.getByRole('textbox', { name: 'Strategy selectors' }).fill('observer');
  await button(setup, 'Review refresh').click();
  await leaveDuringRead(
    page,
    gateway.url,
    button(dialog(page, 'Confirm runtime refresh'), 'Refresh runtime'),
    '/strategies/registry',
    'Strategy operations',
  );
});

test('TC_036 - an abandoned alias assignment is not submitted from a late registry reply', async ({
  page,
  gateway,
  request,
}) => {
  await visit(page, gateway.token, 'Strategy library');
  const row = page.getByRole('row').filter({ hasText: 'observer' });
  await row.getByRole('link').first().click();
  await button(page, 'Assign tag').click();
  const review = dialog(page, 'Assign tag');
  await review.getByRole('textbox', { name: 'Tag', exact: true }).fill('not-sent');
  await leaveDuringRead(
    page,
    gateway.url,
    button(review, 'Assign tag'),
    '/strategies/registry',
    'Strategy library',
  );
  const latest = await (await request.get(gateway.url + '/strategies/modules/observer')).json();
  expect(latest.tagAliases).not.toHaveProperty('not-sent');
});

test('TC_036 - a late control revision cannot add a source after navigation', async ({
  page,
  gateway,
  request,
}) => {
  await visit(page, gateway.token, 'Strategy library');
  await page.getByRole('link', { name: 'Git sources', exact: true }).first().click();
  await button(page, 'Add source').click();
  const form = dialog(page, 'Add a Git source');
  await form.getByRole('textbox', { name: 'Repository address' }).fill(gateway.sourceUrl);
  await leaveDuringRead(
    page,
    gateway.url,
    button(form, 'Add source'),
    '/control/revision',
    'Strategy library',
  );
  const sources = await request.get(gateway.url + '/strategies/sources', {
    headers: { authorization: 'Bearer ' + gateway.token },
    maxRedirects: 0,
  });
  expect((await sources.json()).sources).toEqual([]);
});

test('TC_036 - a late module receipt records the revision but does not redirect an unrelated editor', async ({
  page,
  gateway,
  request,
}) => {
  const address = BASE_URL + '/instances?instance=prior-orders';
  await page.goto(address);
  await grant(page, gateway.token);
  await page.getByRole('link', { name: 'Open revision' }).click();
  await button(page, 'View source').click();
  await button(page, 'Edit source').click();
  const edit = dialog(page, 'Edit source');
  await button(edit, 'Use plain text').click();
  await edit
    .getByRole('textbox', { name: 'Strategy JavaScript source' })
    .fill(
      'module.exports={metadata:{name:"observer",tag:"late-stage",displayName:"Late update probe",events:["Trade"]},create:({helpers})=>({onTrade:(_,e)=>helpers.log("staged",e.symbol)})};',
    );
  await button(edit, 'Review module').click();
  const commit = dialog(page, 'Stage this revision');
  const send = button(commit, 'Stage revision');
  await expect(send).toBeEnabled();
  let writes = 0,
    ready = false,
    release!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route(
    (url) => url.pathname.startsWith('/strategies/modules/') && url.searchParams.has('review'),
    async (route) => {
      if (route.request().method() !== 'PUT') return route.fallback();
      writes++;
      const url = new URL(route.request().url());
      const response = await route.fetch({
        url: gateway.url + url.pathname + url.search,
        maxRedirects: 0,
      });
      expect(response.ok()).toBe(true);
      expect((await response.json()).status).toBe('pending_refresh');
      ready = true;
      await wait;
      await route.fulfill({ response });
    },
  );
  page.on('dialog', async (d) => {
    expect(d.type()).toBe('confirm');
    await d.accept();
  });
  const editor = dialog(page, 'Edit instance');
  const prefix = editor.getByRole('textbox', { name: 'Log prefix' });
  try {
    await send.click();
    await expect.poll(() => ready).toBe(true);
    await page.goBack();
    await expect(page).toHaveURL(address);
    await button(page, 'Edit settings').click();
    await editor.getByRole('tab', { name: 'Guided form' }).click();
    await prefix.fill('second-workspace-input');
    const delivered = page.waitForResponse(
      (r) =>
        r.request().method() === 'PUT' &&
        new URL(r.url()).pathname.startsWith('/strategies/modules/'),
    );
    const refreshed = page.waitForResponse(
      (r) =>
        r.request().method() === 'GET' &&
        new URL(r.url()).pathname === '/strategy/instances/prior-orders',
    );
    release();
    expect((await delivered).ok()).toBe(true);
    expect((await refreshed).ok()).toBe(true);
    await page.waitForLoadState('networkidle');
  } finally {
    release();
  }
  await expect(page).toHaveURL(address);
  await expect(prefix).toHaveValue('second-workspace-input');
  expect(writes).toBe(1);
  const manifest = await (await request.get(gateway.url + '/strategies/registry')).json();
  expect(manifest.registry.observer.tags['late-stage']).toBeTruthy();
  const loaded = await (await request.get(gateway.url + '/strategies/modules/observer')).json();
  expect(loaded.tagAliases).not.toHaveProperty('late-stage');
});

test('TC_036 - going back from refresh preparation to the same library cannot revive an earlier review', async ({
  page,
  gateway,
}) => {
  await page.goto(BASE_URL + '/library');
  await grant(page, gateway.token);
  await page.getByRole('link', { name: 'Arrival monitor', exact: true }).click();
  await button(page, 'Refresh runtime').click();
  const setup = dialog(page, 'Refresh runtime');
  const writes = await leaveDuringRead(
    page,
    gateway.url,
    button(setup, 'Review refresh'),
    '/strategies/registry',
    'Strategy library',
  );
  await page.goForward();
  await expect(page.getByRole('heading', { name: 'Arrival monitor', exact: true })).toBeVisible();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  expect(writes).toEqual([]);
});

test('TC_036 - leaving the source directory before the control read finishes does not start synchronization', async ({
  page,
  gateway,
  request,
}) => {
  await visit(page, gateway.token, 'Strategy library');
  await page.getByRole('link', { name: 'Git sources', exact: true }).first().click();
  await button(page, 'Add source').click();
  const form = dialog(page, 'Add a Git source');
  await form.getByRole('textbox', { name: 'Repository address' }).fill(gateway.sourceUrl);
  await button(form, 'Add source').click();
  await expect(form).toBeHidden();
  await leaveDuringRead(
    page,
    gateway.url,
    button(page, 'Sync ' + gateway.sourceUrl),
    '/control/revision',
    'Strategy library',
  );
  const sources = await request.get(gateway.url + '/strategies/sources', {
    headers: { authorization: 'Bearer ' + gateway.token },
    maxRedirects: 0,
  });
  const [source] = (await sources.json()).sources;
  expect(source.syncRevision).toBe(0);
  expect(source.commit).toBeFalsy();
});

for (const item of [
  {
    name: 'registry',
    page: '/library',
    path: '/strategies/registry',
    action: 'Download registry',
    pending: 'Reading registry…',
    notice: 'Registry download requested',
  },
  {
    name: 'replay',
    page: '/markets/archive?key=okx:SPOT:X-Y&feed=1m&from=1767225600000&to=1767225720000',
    path: '/markets/replay',
    action: 'Export replay · NDJSON',
    pending: 'Preparing replay…',
    notice: 'Replay download requested',
  },
  {
    name: 'snapshot',
    page: '/recovery',
    path: '/context/backup',
    action: 'Download JSON',
    pending: 'Download JSON',
    notice: 'Snapshot download requested',
  },
]) {
  test(`TC_036 - returning to the same URL does not revive a pending ${item.name} download`, async ({
    page,
    gateway,
  }) => {
    const trigger = button(page, item.action);
    // Let the initial registry/snapshot query finish before holding the explicit export.
    const initial =
      item.name !== 'replay' &&
      page.waitForResponse((response) => new URL(response.url()).pathname === item.path);
    await page.goto(BASE_URL + item.page);
    if (initial) expect((await initial).status()).toBe(200);
    await expect(trigger).toBeEnabled();

    const files: string[] = [];
    page.on('download', (file) => files.push(file.suggestedFilename()));
    await leaveDuringRead(page, gateway.url, trigger, item.path, async () => {
      const pending = button(page, item.pending);
      await expect(pending).toBeDisabled();
      await expect(pending).toBeFocused();
      await page.keyboard.press('Enter');
      if (item.name === 'registry') {
        await page.getByRole('link', { name: 'Simulations', exact: true }).click();
        await expect(page.getByRole('heading', { name: 'Simulations', exact: true })).toBeVisible();
        await page.goBack();
        await expect(trigger).toBeEnabled();
      } else {
        // Model a persisted document without depending on browser cache admission.
        await page.evaluate(() => {
          window.dispatchEvent(new PageTransitionEvent('pagehide', { persisted: true }));
          window.dispatchEvent(new PageTransitionEvent('pageshow', { persisted: true }));
        });
      }
    });
    await expect(trigger).toBeEnabled();
    const notices = page.getByText(item.notice, { exact: true });
    expect({ files, notices: await notices.count() }).toEqual({ files: [], notices: 0 });

    const download = page.waitForEvent('download');
    await trigger.press('Enter');
    expect(await (await download).failure()).toBeNull();
    await expect(page.getByRole('region', { name: 'Notifications' })).toContainText(item.notice);
    expect(files).toHaveLength(1);
    await expect(trigger).toBeFocused();
  });
}
