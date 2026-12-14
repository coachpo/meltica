import { createHash } from 'node:crypto';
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

async function openFromList(page: Page) {
  await page.goto(BASE_URL + '/connections');
  await page.getByRole('link', { name: 'Adapter catalog', exact: true }).click();
  await page
    .locator('section')
    .filter({ has: page.getByRole('heading', { name: 'Binance Spot' }) })
    .getByRole('link', { name: 'Add provider' })
    .click();
  const form = page.getByRole('dialog', { name: 'Add provider' });
  await expect(form).toBeVisible();
  return form;
}

test('TC_035 - declining two traversals keeps the same draft, history and next Back target', async ({
  page,
}) => {
  const actions = observe(page);
  const form = await openFromList(page);
  const name = form.getByRole('textbox', { name: 'Provider name' });
  const depth = form.getByRole('textbox', { name: 'Snapshot depth' });
  const key = form.getByLabel('API key', { exact: true });
  await name.fill('do-not-submit');
  await key.fill('temporary-test-value');
  await depth.fill('125');
  const address = page.url();
  const length = await page.evaluate(() => history.length);
  const prompts: string[] = [];
  page.on('dialog', async (dialog) => {
    prompts.push(dialog.type());
    if (prompts.length <= 2) await dialog.dismiss();
    else await dialog.accept();
  });

  // A multi-entry request and then a single Back must both stay put.
  for (const distance of [2, 1]) {
    await depth.press('End');
    await page.evaluate((steps) => history.go(-steps), distance);
    await expect.poll(() => prompts.length).toBe(3 - distance);
    await expect(page).toHaveURL(address);
    await expect(depth).toBeFocused();
    await expect(key).toHaveValue('temporary-test-value');
    await expect(name).toHaveValue('do-not-submit');
    expect(await page.evaluate(() => history.length)).toBe(length);
  }

  await depth.fill('150');
  await page.goBack();
  await expect(page).toHaveURL(BASE_URL + '/connections/adapters');
  await expect(form).toHaveCount(0);
  expect(prompts).toEqual(['confirm', 'confirm', 'confirm']);
  await page.goForward();
  await expect(page).toHaveURL(address);
  await expect(name).toHaveValue('do-not-submit');
  await expect(depth).toHaveValue('150');
  await expect(key).toHaveValue('');
  expect(actions).toEqual([]);
});

test('TC_035 - declining Forward preserves both forward destinations and does not reopen a different draft', async ({
  page,
}) => {
  const actions = observe(page);
  const form = await openFromList(page);
  const end = page.url();
  await page.goBack();
  await expect(page).toHaveURL(BASE_URL + '/connections/adapters');
  await page.goBack();
  await expect(page).toHaveURL(BASE_URL + '/connections');
  await page.getByRole('button', { name: 'Add provider' }).click();
  const name = form.getByRole('textbox', { name: 'Provider name' });
  await name.fill('list-only-draft');
  const prompts: string[] = [];
  page.on('dialog', async (dialog) => {
    prompts.push(dialog.type());
    if (prompts.length === 1) await dialog.dismiss();
    else await dialog.accept();
  });
  await page.evaluate(() => history.forward());
  await expect.poll(() => prompts.length).toBe(1);
  await expect(page).toHaveURL(BASE_URL + '/connections');
  await expect(name).toHaveValue('list-only-draft');
  await name.press('End');
  await page.goForward();
  await expect(page).toHaveURL(BASE_URL + '/connections/adapters');
  await expect(form).toHaveCount(0);
  await page.goForward();
  await expect(page).toHaveURL(end);
  await expect(name).toHaveValue('');
  expect(prompts).toEqual(['confirm', 'confirm']);
  expect(actions).toEqual([]);
});

for (const interruption of ['return', 'cancellation']) {
  test(
    'TC_035 - finishing a source preview during Back ' +
      interruption +
      ' keeps the original review',
    async ({ page, gateway }) => {
      await page.goto(BASE_URL + '/library');
      await grant(page, gateway.token);
      await page.getByRole('link', { name: 'Arrival monitor', exact: true }).click();
      await page.getByRole('button', { name: 'View source', exact: true }).click();
      await page.getByRole('button', { name: 'Edit source', exact: true }).click();
      const editor = page.getByRole('dialog', { name: 'Edit source' });
      await editor.getByRole('button', { name: 'Use plain text' }).click();
      const input = editor.getByRole('textbox', { name: 'Strategy JavaScript source' });
      const original = await input.inputValue();
      const hash = createHash('sha256').update(original).digest('hex');
      const source = original + '\n// unsaved note';
      await input.fill(source);
      const address = page.url();
      const writes: string[] = [];
      page.on('request', (req) => {
        if (['POST', 'PUT', 'DELETE'].includes(req.method())) {
          const url = new URL(req.url());
          writes.push(req.method() + ' ' + url.pathname + url.search);
        }
      });

      // Release the real response in the browser's own navigation turn. Waiting
      // for a Playwright round trip can miss the interval between history entries.
      await page.evaluate(() => {
        const navigation = (window as Window & { navigation?: EventTarget }).navigation;
        if (!navigation) throw new Error('Navigation events are required for this scenario.');
        const read = Response.prototype.arrayBuffer;
        Response.prototype.arrayBuffer = async function () {
          const bytes = await read.call(this);
          if (this.url && new URL(this.url).searchParams.has('preview')) {
            Response.prototype.arrayBuffer = read;
            await new Promise<void>((resolve) => {
              const events = new AbortController();
              const release = () => {
                events.abort();
                resolve();
              };
              navigation.addEventListener('currententrychange', release, { signal: events.signal });
              navigation.addEventListener('navigateerror', release, { signal: events.signal });
              performance.mark('preview-ready');
            });
          }
          return bytes;
        };
      });
      await editor.getByRole('button', { name: 'Review module' }).click();
      await page.waitForFunction(() => performance.getEntriesByName('preview-ready').length > 0);
      const prompts: string[] = [];
      page.on('dialog', async (dialog) => {
        prompts.push(dialog.type());
        await dialog.dismiss();
      });
      await page.evaluate((interrupt) => {
        if (interrupt) {
          const navigation = (window as Window & { navigation?: EventTarget }).navigation;
          if (!navigation) throw new Error('Navigation events are required for this scenario.');
          navigation.addEventListener(
            'navigate',
            (event) => {
              event.preventDefault();
              performance.mark('traversal-canceled');
            },
            { once: true },
          );
        }
        history.back();
      }, interruption === 'cancellation');
      if (interruption === 'cancellation')
        await page.waitForFunction(
          () => performance.getEntriesByName('traversal-canceled').length === 1,
        );
      const review = page.getByRole('dialog', { name: 'Stage this revision' });
      await expect(review).toBeVisible();
      await expect(page).toHaveURL(address);
      expect(prompts).toEqual(['confirm']);
      await review.getByRole('button', { name: 'Cancel' }).click();
      await expect(input).toHaveValue(source);
      expect(writes).toEqual([
        'PUT /strategies/modules/' +
          encodeURIComponent('observer@sha256:' + hash) +
          '?preview=true',
      ]);
    },
  );
}

test('TC_035 - a Back queued during a refusal cannot take ownership of the editor', async ({
  page,
}) => {
  const writes = observe(page);
  const form = await openFromList(page);
  const name = form.getByRole('textbox', { name: 'Provider name' });
  await name.fill('overlapping');
  const address = page.url();
  const prompts: string[] = [];
  page.on('dialog', async (dialog) => {
    prompts.push(dialog.type());
    if (prompts.length === 1) await dialog.dismiss();
    else await dialog.accept();
  });
  await page.evaluate(() => {
    const navigation = (window as Window & { navigation?: EventTarget }).navigation;
    if (!navigation) throw new Error('Navigation events are required for this scenario.');
    navigation.addEventListener(
      'currententrychange',
      () => {
        performance.mark('queued-back');
        history.back();
      },
      { once: true },
    );
    history.back();
  });
  await page.waitForFunction(() => performance.getEntriesByName('queued-back').length > 0);
  await expect(page).toHaveURL(address);
  await expect(name).toBeFocused();
  await expect(name).toHaveValue('overlapping');
  await name.press('End');
  expect(prompts).toEqual(['confirm']);

  await page.goBack();
  await expect(page).toHaveURL(BASE_URL + '/connections/adapters');
  await expect(form).toHaveCount(0);
  await page.goForward();
  await expect(name).toHaveValue('overlapping');
  expect(prompts).toEqual(['confirm', 'confirm']);
  expect(writes).toEqual([]);
});

test('TC_035 - an interrupted return displays the actual destination without an unhandled error', async ({
  page,
}) => {
  const writes = observe(page);
  const { form } = await start(page);
  const errors: string[] = [];
  page.on('pageerror', (error) => errors.push(error.message));
  const prompts: string[] = [];
  page.on('dialog', async (dialog) => {
    prompts.push(dialog.type());
    await dialog.dismiss();
  });
  await page.evaluate(() => {
    const navigation = (window as Window & { navigation?: EventTarget }).navigation;
    if (!navigation) throw new Error('Navigation events are required for this scenario.');
    const address = location.href;
    navigation.addEventListener('navigate', (event) => {
      const move = event as Event & { navigationType: string; destination: { url: string } };
      if (move.navigationType === 'traverse' && move.destination.url === address) {
        event.preventDefault();
        performance.mark('return-interrupted');
      }
    });
    history.back();
  });
  await page.waitForFunction(() => performance.getEntriesByName('return-interrupted').length > 0);
  await expect(page).toHaveURL(BASE_URL + '/connections/adapters');
  await expect(page.getByRole('heading', { name: 'Adapter catalog' })).toBeVisible();
  await expect(form).toHaveCount(0);
  expect(prompts).toEqual(['confirm']);
  expect(errors).toEqual([]);
  expect(writes).toEqual([]);
});

test('TC_035 - a newer route replacement supersedes a queued editor return', async ({ page }) => {
  const writes = observe(page);
  // Next's native History API integration updates search parameters within
  // a route. All three entries must belong to the connections workspace.
  await page.goto(BASE_URL + '/connections');
  await page.getByRole('link', { name: 'fixture-books', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'fixture-books', exact: true })).toBeVisible();
  await page.evaluate(() => history.pushState(null, '', '/connections?adapter=binance'));
  const form = page.getByRole('dialog', { name: 'Add provider' });
  await form.getByRole('textbox', { name: 'Provider name' }).fill('earlier-draft');
  const prompts: string[] = [];
  page.on('dialog', async (dialog) => {
    prompts.push(dialog.type());
    await dialog.dismiss();
  });
  const target = BASE_URL + '/connections?provider=fixture-account';
  await page.evaluate((url) => {
    const navigation = (window as Window & { navigation?: EventTarget }).navigation;
    if (!navigation) throw new Error('Navigation events are required for this scenario.');
    navigation.addEventListener(
      'navigatesuccess',
      () => {
        history.replaceState(null, '', url);
        performance.mark('replacement');
      },
      { once: true },
    );
    history.back();
  }, target);
  await page.waitForFunction(() => performance.getEntriesByName('replacement').length > 0);
  await expect(page.getByRole('heading', { name: 'fixture-account', exact: true })).toBeVisible();
  await expect(form).toHaveCount(0);
  await expect(page).toHaveURL(target);
  await page.goBack();
  await expect(page).toHaveURL(BASE_URL + '/connections');
  expect(prompts).toEqual(['confirm']);
  expect(writes).toEqual([]);
});
