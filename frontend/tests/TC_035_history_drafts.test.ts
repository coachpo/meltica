import type { Page } from '@playwright/test';
import { test, expect, grant, BASE_URL, discard } from './test-helpers';

function observe(page: Page) {
  const actions: string[] = [];
  page.on('request', (req) => {
    if (['POST', 'PUT', 'DELETE'].includes(req.method())) actions.push(new URL(req.url()).pathname);
  });
  return actions;
}

async function start(page: Page) {
  await page.goto(BASE_URL + '/connections/adapters');
  await page
    .locator('section')
    .filter({ has: page.getByRole('heading', { name: 'Binance Spot' }) })
    .getByRole('link', { name: 'Add provider' })
    .click();
  const form = page.getByRole('dialog', { name: 'Add provider' });
  const name = form.getByRole('textbox', { name: 'Provider name' });
  const depth = form.getByRole('textbox', { name: 'Snapshot depth' });
  await name.fill('local-unsubmitted');
  await depth.fill('125');
  return { form, name, depth };
}

test('TC_035 - returning from the adapter catalog recovers public fields only, never credentials or startup', async ({
  page,
}) => {
  const actions = observe(page);
  const { form, name, depth } = await start(page);
  const startup = form.getByRole('checkbox', { name: 'Request startup after saving' });
  const key = form.getByLabel('API key', { exact: true });
  const secret = form.getByLabel('API secret', { exact: true });
  await key.fill('test-only-id');
  await secret.fill('test-only-secret');
  await startup.check();
  page.on('dialog', async (d) => {
    expect(d.type()).toBe('confirm');
    await d.accept();
  });
  await page.goBack();
  await expect(page.getByRole('heading', { name: 'Adapter catalog' })).toBeVisible();
  await expect(form).toHaveCount(0);
  await page.goForward();
  await expect(name).toHaveValue('local-unsubmitted');
  await expect(depth).toHaveValue('125');
  await expect(form).toContainText('Public fields restored in this tab');
  await expect(key).toHaveValue('');
  await expect(secret).toHaveValue('');
  await expect(startup).not.toBeChecked();
  const exposed = await page.evaluate(() =>
    /test-only-(id|secret)|local-unsubmitted/.test(
      JSON.stringify([location.href, history.state, localStorage, sessionStorage]),
    ),
  );
  expect(exposed).toBe(false);
  await form.getByRole('button', { name: 'Cancel' }).click();
  await discard(page);
  await expect(form).toBeHidden();
  await page.getByRole('link', { name: 'Adapter catalog', exact: true }).click();
  await page
    .locator('section')
    .filter({ has: page.getByRole('heading', { name: 'Binance Spot' }) })
    .getByRole('link', { name: 'Add provider' })
    .click();
  await expect(name).toHaveValue('');
  await expect(depth).not.toHaveValue('125');
  expect(actions).toEqual([]);
});

test('TC_035 - a different gateway authorization never recovers an interrupted provider draft', async ({
  page,
  gateway,
}) => {
  const actions = observe(page);
  const { name, depth } = await start(page);
  page.on('dialog', async (d) => {
    expect(d.type()).toBe('confirm');
    await d.accept();
  });
  await page.goBack();
  await expect(page.getByRole('heading', { name: 'Adapter catalog' })).toBeVisible();
  await grant(page, gateway.token);
  await page.goForward();
  await expect(name).toHaveValue('');
  await expect(depth).not.toHaveValue('125');
  expect(actions).toEqual([]);
});

test('TC_035 - history navigation out of account review does not carry a confirmation into the list', async ({
  page,
  gateway,
}) => {
  const actions = observe(page);
  await page.goto(BASE_URL + '/connections');
  await grant(page, gateway.token);
  await page.getByRole('link', { name: 'fixture-account', exact: true }).click();
  const edit = page.getByRole('button', { name: 'Edit settings' });
  await edit.click();
  const form = page.getByRole('dialog', { name: 'Edit provider' });
  const clear = form.getByRole('checkbox', {
    name: 'Clear stored credentials before applying these settings',
  });
  const depth = form.getByRole('textbox', { name: 'Snapshot depth' });
  await depth.fill('88');
  await clear.check();
  await form.getByRole('button', { name: 'Review changes' }).click();
  const review = page.getByRole('dialog', { name: 'Replace provider settings' });
  await expect(review.getByRole('button', { name: 'Save provider' })).toBeEnabled();
  page.on('dialog', async (d) => {
    expect(d.type()).toBe('confirm');
    await d.accept();
  });
  await page.goBack();
  await expect(page).toHaveURL(BASE_URL + '/connections');
  await expect(form).toHaveCount(0);
  await expect(review).toHaveCount(0);
  await page.goForward();
  await edit.click();
  await expect(depth).toHaveValue('88');
  await expect(clear).not.toBeChecked();
  await expect(review).toHaveCount(0);
  expect(actions).toEqual([]);
});

test('TC_035 - an explicit adapter choice cannot inherit a different venue from an interrupted draft', async ({
  page,
}) => {
  const actions = observe(page);
  const { form, name, depth } = await start(page);
  const adapter = form.getByRole('combobox', { name: 'Adapter', exact: true });
  await adapter.selectOption('okx');
  await depth.fill('77');
  page.on('dialog', async (d) => {
    expect(d.type()).toBe('confirm');
    await d.accept();
  });
  await page.goBack();
  await expect(page.getByRole('heading', { name: 'Adapter catalog' })).toBeVisible();
  await page
    .locator('section')
    .filter({ has: page.getByRole('heading', { name: 'Binance Spot' }) })
    .getByRole('link', { name: 'Add provider' })
    .click();
  await expect(adapter).toHaveValue('binance');
  await expect(depth).not.toHaveValue('77');
  await expect(name).toHaveValue('');
  expect(actions).toEqual([]);
});

test('TC_035 - returning during a read-only comparison keeps only the public draft and does not reopen review', async ({
  page,
  gateway,
}) => {
  const actions = observe(page);
  await page.goto(BASE_URL + '/connections');
  await grant(page, gateway.token);
  await page.getByRole('link', { name: 'fixture-account', exact: true }).click();
  const edit = page.getByRole('button', { name: 'Edit settings' });
  await edit.click();
  const form = page.getByRole('dialog', { name: 'Edit provider' });
  const depth = form.getByRole('textbox', { name: 'Snapshot depth' });
  await depth.fill('99');
  const path = '/strategy/instances';
  let release!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  let held = false;
  await page.route(
    (url) => url.pathname === path,
    async (route) => {
      if (held || route.request().method() !== 'GET') return route.fallback();
      const response = await route.fetch({ url: gateway.url + path, maxRedirects: 0 });
      held = true;
      await wait;
      await route.fulfill({ response });
    },
  );
  page.on('dialog', async (d) => {
    expect(d.type()).toBe('confirm');
    await d.accept();
  });
  try {
    await form.getByRole('button', { name: 'Review changes' }).click();
    await expect.poll(() => held).toBe(true);
    await page.goBack();
    await expect(page.getByRole('heading', { name: 'Connections', exact: true })).toBeVisible();
  } finally {
    release();
  }
  await page.goForward();
  await edit.click();
  await expect(depth).toHaveValue('99');
  await expect(form.getByRole('button', { name: 'Review changes' })).toBeEnabled();
  await expect(page.getByRole('dialog', { name: 'Replace provider settings' })).toHaveCount(0);
  expect(actions).toEqual([]);
});

test('TC_035 - a cancelable browser Back keeps the editor on a refusal and accepting leaves once', async ({
  page,
}) => {
  const actions = observe(page);
  const { form, name, depth } = await start(page);
  const address = page.url();
  const prompts: string[] = [];
  page.on('dialog', async (dialog) => {
    prompts.push(dialog.message());
    if (prompts.length === 1) await dialog.dismiss();
    else await dialog.accept();
  });
  // A browser can omit Navigation or expose a stale history entry. Verify
  // its actual capability, not a particular browser or version string.
  const current = await page.evaluate(
    () =>
      (window as Window & { navigation?: { currentEntry?: { url?: string } } }).navigation
        ?.currentEntry?.url === location.href,
  );
  if (current) {
    await page.evaluate(() => window.history.back());
    await expect.poll(() => prompts.length).toBe(1);
    expect(prompts[0]).toContain('Unsaved edits may be lost.');
    await expect(page).toHaveURL(address);
    await expect(name).toHaveValue('local-unsubmitted');
    await expect(depth).toHaveValue('125');
    await depth.fill('175');
  } else {
    await expect(
      form.getByText('Browser Back may lose unsaved edits.', { exact: false }),
    ).toBeVisible();
  }
  await page.goBack();
  await expect(page).toHaveURL(BASE_URL + '/connections/adapters');
  expect(prompts.length).toBe(current ? 2 : 0);
  await page.goForward();
  await expect(page).toHaveURL(address);
  await expect(depth).toHaveValue(current ? '175' : '125');
  expect(actions).toEqual([]);
});

test('TC_035 - source preview is still editable work, not permission to discard or stage', async ({
  page,
  gateway,
}) => {
  await page.goto(BASE_URL + '/library');
  await grant(page, gateway.token);
  await page.getByRole('link', { name: 'Arrival monitor', exact: true }).click();
  await page.getByRole('button', { name: 'View source', exact: true }).click();
  await page.getByRole('button', { name: 'Edit source', exact: true }).click();
  const edit = page.getByRole('dialog', { name: 'Edit source' });
  await edit.getByRole('button', { name: 'Use plain text' }).click();
  const input = edit.getByRole('textbox', { name: 'Strategy JavaScript source' });
  const code =
    'module.exports={metadata:{name:"observer",tag:"review-exit",displayName:"Arrival inspector",events:["Trade"]},create:({helpers})=>({onTrade:(_,e)=>helpers.log("unpublished",e.symbol)})};';
  await input.fill(code);
  const current = await page.evaluate(
    () =>
      (window as Window & { navigation?: { currentEntry?: { url?: string } } }).navigation
        ?.currentEntry?.url === location.href,
  );
  let held = false,
    writes = 0,
    release!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route(
    (url) =>
      url.pathname.startsWith('/strategies/modules/') && url.searchParams.get('preview') === 'true',
    async (route) => {
      if (route.request().method() !== 'PUT') return route.fallback();
      const url = new URL(route.request().url());
      const response = await route.fetch({
        url: gateway.url + url.pathname + url.search,
        maxRedirects: 0,
      });
      expect(response.ok()).toBe(true);
      held = true;
      await wait;
      await route.fulfill({ response });
    },
  );
  page.on('request', (req) => {
    if (
      ['POST', 'PUT', 'DELETE'].includes(req.method()) &&
      !new URL(req.url()).searchParams.has('preview')
    )
      writes++;
  });
  const prompts: string[] = [];
  page.on('dialog', async (d) => {
    prompts.push(d.message());
    await d.dismiss();
  });
  try {
    await edit.getByRole('button', { name: 'Review module' }).click();
    await expect.poll(() => held).toBe(true);
    if (current) {
      await page.evaluate(() => window.history.back());
      await expect.poll(() => prompts.length).toBe(1);
      expect(prompts[0]).toContain('Unsaved edits may be lost.');
    } else
      await expect(
        edit.getByText('Browser Back may lose unsaved edits.', { exact: false }),
      ).toBeVisible();
    await expect(input).toHaveValue(code);
  } finally {
    release();
  }
  const review = page.getByRole('dialog', { name: 'Stage this revision' });
  await expect(review).toBeVisible();
  await review.getByRole('button', { name: 'Cancel' }).click();
  await expect(input).toHaveValue(code);
  expect(writes).toBe(0);
});

test('TC_035 - declining Back still allows keeping or explicitly discarding an unsubmitted draft', async ({
  page,
}) => {
  const actions = observe(page);
  const { form, name, depth } = await start(page);
  const address = page.url();
  const current = await page.evaluate(
    () =>
      (window as Window & { navigation?: { currentEntry?: { url?: string } } }).navigation
        ?.currentEntry?.url === location.href,
  );
  if (current) {
    const messages: string[] = [];
    page.once('dialog', async (dialog) => {
      messages.push(dialog.message());
      await dialog.dismiss();
    });
    await page.evaluate(() => window.history.back());
    await expect.poll(() => messages.length).toBe(1);
    expect(messages[0]).toContain('Unsaved edits may be lost.');
    expect(messages[0]).toContain('Back again may skip a page.');
    await expect(page).toHaveURL(address);
  } else {
    await expect(
      form.getByText('Browser Back may lose unsaved edits.', { exact: false }),
    ).toBeVisible();
  }
  await expect(name).toHaveValue('local-unsubmitted');
  await expect(depth).toHaveValue('125');
  await depth.fill('175');
  const close = form.getByRole('button', { name: 'Close dialog' });
  await close.click();
  const discardPrompt = page.getByRole('dialog', { name: 'Unsaved changes' });
  await discardPrompt.getByRole('button', { name: 'Keep editing' }).click();
  await expect(depth).toHaveValue('175');
  await expect(page).toHaveURL(address);
  await close.press('Enter');
  await discard(page);
  await expect(form).toBeHidden();
  await expect(page).toHaveURL(BASE_URL + '/connections');
  expect(actions).toEqual([]);
});
