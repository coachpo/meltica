import type { APIRequestContext, Page } from '@playwright/test';
import { test, expect, grant, BASE_URL } from './test-helpers';

function otherOperator(request: APIRequestContext, gateway: { url: string; token: string }) {
  const instance = gateway.url + '/strategy/instances/prior-orders';
  const read = async () => (await request.get(instance)).json();
  const headers = async () => {
    const { revision } = await (await request.get(gateway.url + '/control/revision')).json();
    return { Authorization: 'Bearer ' + gateway.token, 'X-Meltica-Revision': revision };
  };
  return {
    read,
    async start() {
      const response = await request.post(instance + '/start', {
        headers: await headers(),
        maxRedirects: 0,
      });
      expect(response.ok()).toBe(true);
      expect((await read()).running).toBe(true);
    },
    async update(replace: boolean) {
      const current = await read();
      const strategy = {
        ...current.strategy,
        config: { ...current.strategy.config, prefix: 'changed by another operator' },
      };
      const scope = replace ? { 'fixture-books': { symbols: ['ETH-USDT'] } } : current.scope;
      const response = await request.put(instance, {
        headers: await headers(),
        data: { id: current.id, strategy, scope },
        maxRedirects: 0,
      });
      expect(response.status()).toBe(200);
      const next = await read();
      expect(next.strategy.config.prefix).toBe('changed by another operator');
      expect(next.originId !== current.originId).toBe(replace);
      expect(next.running).toBe(!replace);
    },
  };
}

async function submit(page: Page, path: string, name: string) {
  const dialog = page.getByRole('dialog', {
    name: name === 'Refresh runtime' ? 'Confirm runtime refresh' : name,
    exact: true,
  });
  const reply = page.waitForResponse(
    (r) => new URL(r.url()).pathname === path && r.request().method() === 'POST',
  );
  await dialog.getByRole('button', { name, exact: true }).click();
  expect((await reply).status()).toBe(412);
  await expect(dialog.getByText('gateway state changed; review this action again')).toBeVisible();
}

test('TC_026 - a refresh approval does not follow a configuration change on the same origin', async ({
  page,
  gateway,
  request,
}) => {
  const other = otherOperator(request, gateway);
  await other.start();
  await page.goto(BASE_URL + '/library');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Refresh runtime', exact: true }).click();
  await page.getByRole('textbox', { name: 'Strategy selectors' }).fill('observer');
  await page.getByRole('button', { name: 'Review refresh', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Confirm runtime refresh' });
  await expect(dialog.getByText(/prior-orders/)).toBeVisible();
  await other.update(false);
  await submit(page, '/strategies/refresh', 'Refresh runtime');
  expect((await other.read()).running).toBe(true);
});

test('TC_026 - stopping a provider cannot stop a replacement using a reviewed display name', async ({
  page,
  gateway,
  request,
}) => {
  const other = otherOperator(request, gateway);
  await other.start();
  await page.goto(BASE_URL + '/connections');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Stop provider fixture-books' }).click();
  const dialog = page.getByRole('dialog', { name: 'Stop provider' });
  await expect(dialog.getByText(/prior-orders/)).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'Stop provider' })).toBeEnabled();
  await other.update(true);
  await other.start();
  await submit(page, '/providers/fixture-books/stop', 'Stop provider');
  expect((await other.read()).running).toBe(true);
  expect((await (await request.get(gateway.url + '/providers/fixture-books')).json()).running).toBe(
    true,
  );
});

test('TC_026 - resuming requires a new review after an instance changes even if the same halt is latched', async ({
  page,
  gateway,
  request,
}) => {
  const other = otherOperator(request, gateway);
  const read = async () => (await (await request.get(gateway.url + '/risk/limits')).json()).state;
  await other.start();
  await page.goto(BASE_URL + '/risk');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Stop new orders', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Stop new spot orders?' })
    .getByRole('button', { name: 'Stop new orders' })
    .click();
  const resume = page.getByRole('button', { name: 'Resume orders', exact: true });
  await resume.click();
  const halted = await read();
  const dialog = page.getByRole('dialog', { name: 'Lift this halt?' });
  const confirm = dialog.getByRole('button', { name: 'Resume orders' });
  await expect(confirm).toBeEnabled();
  // Change only strategy configuration in the credential-free fixture.
  await other.update(false);
  expect((await read()).revision).toBe(halted.revision);
  const response = page.waitForResponse(
    (r) => new URL(r.url()).pathname === '/risk/resume' && r.request().method() === 'POST',
  );
  await confirm.click();
  expect((await response).status()).toBe(412);
  await expect(dialog.getByText('gateway state changed; review this action again')).toBeVisible();
  await expect(confirm).toBeDisabled();
  expect((await read()).halted).toBe(true);
  await page.keyboard.press('Escape');
  await resume.click();
  await confirm.click();
  await expect(dialog).toBeHidden();
  expect((await read()).halted).toBe(false);
});

async function changeBooks(request: APIRequestContext, gateway: { url: string; token: string }) {
  const url = gateway.url + '/providers/fixture-books';
  const headers = async () => {
    const { revision } = await (await request.get(gateway.url + '/control/revision')).json();
    return { Authorization: 'Bearer ' + gateway.token, 'X-Meltica-Revision': revision };
  };
  const provider = async () => (await request.get(url)).json();
  const before = await provider();
  const stopped = await request.post(url + '/stop', { headers: await headers(), maxRedirects: 0 });
  expect(stopped.status()).toBe(200);
  const next = await request.put(url, {
    headers: await headers(),
    data: {
      name: 'fixture-books',
      adapter: { identifier: 'binance', config: { snapshot_depth: 50 } },
      enabled: true,
    },
    maxRedirects: 0,
  });
  expect(next.status()).toBe(200);
  await expect.poll(async () => (await provider()).running).toBe(true);
  const replaced = await provider();
  expect(replaced.revision).not.toEqual(before.revision);
  return replaced.revision as string;
}

for (const polled of [false, true]) {
  const title = polled
    ? 'a background provider warning cannot stand in for the instance review result'
    : 'editing a running instance does not follow a replaced provider';
  test(`TC_026 - ${title}`, async ({ page, gateway, request }) => {
    const other = otherOperator(request, gateway);
    await other.start();
    const original = await other.read();
    if (polled) await page.clock.install();
    await page.goto(BASE_URL + '/instances');
    await grant(page, gateway.token);
    await page.getByRole('link', { name: 'prior-orders', exact: true }).click();
    await page.getByRole('button', { name: 'Edit settings' }).click();
    const form = page.getByRole('dialog', { name: 'Edit instance' });
    const review = form.getByRole('button', { name: 'Review instance' });
    const guided = form.getByRole('tab', { name: 'Guided form' });
    const prefix = form.getByRole('textbox', { name: 'Log prefix' });
    await expect(review).toBeEnabled();
    await guided.click();
    await expect(guided).toHaveAttribute('aria-selected', 'true');
    await prefix.fill('must be reviewed again');
    await expect(form.getByRole('checkbox', { name: /fixture-books/ })).toBeChecked();
    await expect(form.getByRole('checkbox', { name: 'BTC-USDT', exact: true })).toBeChecked();

    await changeBooks(request, gateway);
    await other.start();
    expect((await other.read()).originId).toBe(original.originId);
    const message =
      'A connection changed during editing. Reopen this editor and review the current provider settings.';
    if (polled) {
      await page.clock.fastForward(11_000);
      await expect(form.getByText(message, { exact: true })).toBeVisible();
    }
    const rejection = form.getByRole('alert').getByText(message, { exact: true });
    await expect(rejection).toHaveCount(0);
    let writes = 0;
    page.on('request', (req) => {
      if (req.method() === 'PUT') writes++;
    });
    await review.click();
    await expect(rejection).toBeVisible({ timeout: 4000 });
    await expect(review).toBeEnabled();
    await expect(page.getByRole('dialog', { name: 'Review instance' })).toHaveCount(0);
    await expect(prefix).toHaveValue('must be reviewed again');
    expect((await other.read()).strategy.config).toEqual(original.strategy.config);
    expect(writes).toBe(0);
  });
}

test('TC_026 - before resuming, review the latest connection even when the previous snapshot is cached', async ({
  page,
  gateway,
  request,
}) => {
  await page.goto(BASE_URL + '/risk');
  await grant(page, gateway.token);
  await expect(page.getByRole('link', { name: 'fixture-books' })).toBeVisible();
  await page.getByRole('button', { name: 'Stop new orders', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Stop new spot orders?' })
    .getByRole('button', { name: 'Stop new orders' })
    .click();
  const resume = page.getByRole('button', { name: 'Resume orders', exact: true });
  await expect(resume).toBeEnabled();
  const version = await changeBooks(request, gateway);
  await resume.click();
  const dialog = page.getByRole('dialog', { name: 'Lift this halt?' });
  await expect(dialog.getByText(version, { exact: true })).toBeVisible({ timeout: 4000 });
  await expect(dialog.getByText('Public data only')).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'Resume orders' })).toBeEnabled();
});

test('TC_026 - the final refresh review resolves staged changes to the exact hashes that will be loaded', async ({
  page,
  gateway,
  request,
}) => {
  const other = otherOperator(request, gateway);
  await other.start();
  const before = await other.read();
  const modules = gateway.url + '/strategies/modules';
  const original = await (await request.get(modules + '/observer/source')).text();
  const stage = async (tag: string) => {
    const source = original.replace('tag: "fixture-1"', 'tag: "' + tag + '"');
    expect(source).not.toBe(original);
    const opts = {
      data: { source, moveLatest: true },
      headers: { Authorization: 'Bearer ' + gateway.token },
      maxRedirects: 0,
    };
    const preview = await request.post(modules + '?preview=true', opts);
    expect(preview.ok()).toBe(true);
    const body = await preview.json();
    const staged = await request.post(
      modules + '?' + new URLSearchParams({ review: body.review.key }),
      opts,
    );
    expect(staged.ok()).toBe(true);
    return body.module.hash as string;
  };
  const stale = await stage('2.0.0');
  await page.goto(BASE_URL + '/library');
  await grant(page, gateway.token);
  await expect(
    page.getByText('Registry latest ' + stale.slice(7, 19), { exact: false }),
  ).toBeVisible();
  await page.getByRole('button', { name: 'Review refresh', exact: true }).click();
  const actual = await stage('3.0.0');
  const setup = page.getByRole('dialog', { name: 'Refresh runtime' });
  await setup.getByRole('button', { name: 'Review refresh', exact: true }).click();
  const confirm = page.getByRole('dialog', { name: 'Confirm runtime refresh' });
  const item = confirm.getByRole('group', { name: 'prior-orders' });
  await expect(item.getByText(actual, { exact: true })).toBeVisible({ timeout: 4000 });
  await expect(item.getByText(before.strategy.hash, { exact: true })).toBeVisible();
  await expect(item.getByText('Restart on the new revision')).toBeVisible();
  await expect(item.getByText(stale, { exact: true })).toHaveCount(0);
  await confirm.getByRole('button', { name: 'Refresh runtime', exact: true }).click();
  await expect(page.getByRole('dialog', { name: 'Refresh results' })).toBeVisible();
  const final = await other.read();
  expect(final.strategy.hash).toBe(actual);
  expect(final.originId).not.toBe(before.originId);
  expect(final.running).toBe(true);

  // Bind the running instance to the explicit latest tag, with no change
  // to its effective revision or its order origin.
  const gate = await (await request.get(gateway.url + '/control/revision')).json();
  const bound = await request.put(gateway.url + '/strategy/instances/prior-orders', {
    headers: { Authorization: 'Bearer ' + gateway.token, 'X-Meltica-Revision': gate.revision },
    data: {
      id: final.id,
      strategy: {
        identifier: 'observer',
        selector: 'observer:latest',
        config: final.strategy.config,
      },
      scope: final.scope,
    },
    maxRedirects: 0,
  });
  expect(bound.status()).toBe(200);
  expect(await other.read()).toMatchObject({
    running: true,
    originId: final.originId,
    strategy: { selector: 'observer:latest', hash: actual },
  });
  // Move a floating alias without refreshing. Moving it to that same
  // target now still restarts the running instance pinned to the old code.
  const { revision } = await (await request.get(gateway.url + '/control/revision')).json();
  const moved = await request.put(modules + '/observer/tags/latest', {
    headers: { Authorization: 'Bearer ' + gateway.token, 'X-Meltica-Revision': revision },
    data: { hash: stale, refresh: false },
    maxRedirects: 0,
  });
  expect(moved.status()).toBe(200);
  expect((await other.read()).strategy.hash).toBe(actual);
  await page.goto(BASE_URL + '/instances?instance=prior-orders');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Edit settings' }).click();
  const editor = page.getByRole('dialog', { name: 'Edit instance' });
  // This form of the same selector is also a settings-only edit.
  await editor.getByRole('button', { name: 'Use plain text' }).click();
  await editor.getByRole('textbox', { name: 'Instance specification' }).fill(
    JSON.stringify({
      id: final.id,
      strategy: {
        identifier: 'OBSERVER:latest',
        selector: 'observer:latest',
        config: final.strategy.config,
      },
      scope: final.scope,
    }),
  );
  await editor.getByRole('tab', { name: 'Guided form' }).click();
  const pins = editor.getByRole('group', { name: 'Revision comparison' });
  await expect(pins.getByText('Saved revision', { exact: true })).toBeVisible();
  await expect(pins.getByText(actual, { exact: true })).toBeVisible();
  await expect(pins.getByText('Loaded alias target', { exact: true })).toBeVisible();
  await expect(pins.getByText(stale, { exact: true })).toBeVisible();
  await editor.getByRole('textbox', { name: 'Log prefix' }).fill('keep the saved pin');
  await editor.getByRole('button', { name: 'Review instance' }).click();
  const save = page.getByRole('dialog', { name: 'Review instance' });
  await expect(save.getByText(actual, { exact: true })).toBeVisible();
  await save.getByRole('button', { name: 'Save settings' }).click();
  await expect(editor).toBeHidden();
  expect((await other.read()).strategy.hash).toBe(actual);
  expect(await other.read()).toMatchObject({ running: true, originId: final.originId });
  await page.goto(BASE_URL + '/library?module=observer');
  await grant(page, gateway.token);
  const latest = page
    .getByRole('table', { name: 'Revision aliases' })
    .getByRole('row')
    .filter({ hasText: 'latest' });
  await latest.getByRole('button', { name: 'Move tag' }).click();
  const move = page.getByRole('dialog', { name: 'Promote to latest' });
  await expect(move.getByRole('combobox', { name: 'Target revision' })).toHaveValue(stale);
  const running = move.getByRole('group', { name: 'prior-orders' });
  await expect(running.getByText('Restart on the new revision')).toBeVisible();
  await expect(running.getByText(actual, { exact: true })).toBeVisible();
  await expect(running.getByText(stale, { exact: true })).toBeVisible();
  await expect(running.getByText('Dry run')).toBeVisible();
  const stopped = move.getByRole('group', { name: 'wallet-user' });
  await expect(stopped.getByText('Save the new pin, stay stopped')).toBeVisible();
  const refresh = move.getByRole('checkbox', { name: 'Refresh matching instances now' });
  await refresh.uncheck();
  await expect(running).toHaveCount(0);
  await refresh.check();
  await move.getByRole('button', { name: 'Promote to latest' }).click();
  await expect(move).toBeHidden();
  expect((await other.read()).strategy.hash).toBe(stale);
  expect((await other.read()).running).toBe(true);
});

test('TC_026 - creation does not silently rebind a reviewed provider', async ({
  page,
  gateway,
  request,
}) => {
  const id = 'new-after-review';
  await page.goto(BASE_URL + '/instances');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Create instance' }).click();
  const form = page.getByRole('dialog', { name: 'Create strategy instance' });
  await form.getByRole('textbox', { name: 'Instance ID' }).fill(id);
  await form.getByRole('combobox', { name: 'Strategy', exact: true }).selectOption('observer');
  await form.getByRole('checkbox', { name: /fixture-books/ }).check();
  await form.getByRole('checkbox', { name: 'BTC-USDT' }).check();
  await form.getByRole('button', { name: 'Review instance' }).click();
  const review = page.getByRole('dialog', { name: 'Review instance' });
  const original = await (await request.get(gateway.url + '/providers/fixture-books')).json();
  await expect(review.getByText(original.revision, { exact: true })).toBeVisible();
  await changeBooks(request, gateway);
  const post = page.waitForResponse(
    (r) => new URL(r.url()).pathname === '/strategy/instances' && r.request().method() === 'POST',
  );
  await review.getByRole('button', { name: 'Create instance', exact: true }).click();
  expect((await post).status()).toBe(412);
  await expect(review.getByRole('button', { name: 'Create instance', exact: true })).toBeDisabled();
  expect((await request.get(gateway.url + '/strategy/instances/' + id)).status()).toBe(404);
});

test('TC_026 - an incomplete refresh receipt cannot announce success or submit the same review twice', async ({
  page,
  gateway,
  request,
}) => {
  await page.goto(BASE_URL + '/library');
  await grant(page, gateway.token);
  const path = '/strategies/refresh';
  let issued = 0;
  await page.route(
    (url) => url.pathname === path,
    async (route) => {
      if (route.request().method() !== 'POST') return route.fallback();
      issued++;
      const response = await route.fetch({ url: gateway.url + path, maxRedirects: 0 });
      expect(response.status()).toBe(200);
      const receipt = await response.json();
      expect(receipt.status).toBe('partial_refresh');
      expect(
        receipt.results.some((item: { instances?: string[] }) =>
          item.instances?.includes('prior-orders'),
        ),
      ).toBe(true);
      await route.fulfill({ response, json: { ...receipt, results: [] } });
    },
  );
  const recheck = async () => {
    await page.getByRole('button', { name: 'Refresh runtime', exact: true }).click();
    await page.getByRole('textbox', { name: 'Strategy selectors' }).fill('observer');
    await page.getByRole('button', { name: 'Review refresh', exact: true }).click();
  };
  await recheck();
  const confirm = page.getByRole('dialog', { name: 'Confirm runtime refresh' });
  await expect(confirm.getByText('prior-orders', { exact: true })).toBeVisible();
  const submit = confirm.getByRole('button', { name: 'Refresh runtime', exact: true });
  await submit.click();
  await expect(
    confirm.getByText(
      'Refresh not confirmed. Check loaded revisions and instance pins before reviewing again.',
      { exact: true },
    ),
  ).toBeVisible();
  await expect(submit).toBeDisabled();
  await expect(page.getByRole('dialog', { name: 'Refresh results' })).toHaveCount(0);
  await expect(page.getByText('Runtime refreshed', { exact: true })).toHaveCount(0);
  expect(issued).toBe(1);
  await page.keyboard.press('Escape');
  await page.keyboard.press('Escape');
  await expect(confirm).toHaveCount(0);
  const state = await (await request.get(gateway.url + '/strategy/instances')).json();
  expect(state.instances.some((item: { id: string }) => item.id === 'prior-orders')).toBe(true);
  await recheck();
  await expect(submit).toBeEnabled();
  expect(issued).toBe(1);
  await confirm.getByRole('button', { name: 'Cancel' }).click();
});

for (const mode of ['refresh', 'tag'] as const) {
  test(
    'TC_026 - report the published catalog, successful pin and rejected settings after a partial ' +
      mode,
    async ({ page, gateway, request }) => {
      const other = otherOperator(request, gateway);
      const endpoint = gateway.url;
      const modules = endpoint + '/strategies/modules';
      const headers = async () => ({
        Authorization: 'Bearer ' + gateway.token,
        'X-Meltica-Revision': (await (await request.get(endpoint + '/control/revision')).json())
          .revision,
      });
      const before = await other.read();
      const change = await request.put(endpoint + '/strategy/instances/prior-orders', {
        headers: await headers(),
        maxRedirects: 0,
        data: {
          id: before.id,
          strategy: { ...before.strategy, config: { ...before.strategy.config, wait: '1s' } },
          scope: before.scope,
        },
      });
      expect(change.status()).toBe(200);
      await other.start();
      const second = async () =>
        (await request.get(endpoint + '/strategy/instances/wallet-user')).json();
      const untouched = await second();
      const source =
        'module.exports={metadata:{name:"observer",displayName:"Timed arrivals",tag:"wait-v2",events:["Trade"],config:[{name:"wait", type:"duration",required:true}]},create({config,helpers}){return {onTrade(_,event){helpers.log(event.symbol,config.wait)}}}};';
      const options = {
        data: { source, moveLatest: mode === 'refresh' },
        headers: { Authorization: 'Bearer ' + gateway.token },
        maxRedirects: 0,
      };
      const preview = await request.post(modules + '?preview=true', options);
      expect(preview.status()).toBe(200);
      const reviewed = await preview.json();
      const next = reviewed.module.hash;
      const pending = await request.post(
        modules + '?' + new URLSearchParams({ review: reviewed.review.key }),
        options,
      );
      expect(pending.status()).toBe(201);
      if (mode === 'tag') {
        const { registryRevision } = await (
          await request.get(endpoint + '/strategies/registry')
        ).json();
        const staged = await request.post(endpoint + '/strategies/refresh', {
          data: { registryRevision, strategies: ['observer:wait-v2'] },
          headers: await headers(),
          maxRedirects: 0,
        });
        expect(staged.status()).toBe(200);
        expect((await other.read()).strategy.hash).toBe(before.strategy.hash);
      }
      await page.goto(BASE_URL + (mode === 'refresh' ? '/library' : '/library?module=observer'));
      await grant(page, gateway.token);
      const title = mode === 'refresh' ? 'Confirm runtime refresh' : 'Promote to latest';
      const review = page.getByRole('dialog', { name: title });
      if (mode === 'refresh') {
        await page.getByRole('button', { name: 'Review refresh', exact: true }).click();
        await page
          .getByRole('dialog', { name: 'Refresh runtime' })
          .getByRole('button', { name: 'Review refresh' })
          .click();
      } else {
        await page
          .getByRole('table', { name: 'Revision aliases' })
          .getByRole('row')
          .filter({ hasText: 'latest' })
          .getByRole('button', { name: 'Move tag' })
          .click();
        await review.getByRole('combobox', { name: 'Target revision' }).selectOption(next);
        await expect(
          review.getByRole('checkbox', { name: 'Refresh matching instances now' }),
        ).toBeChecked();
      }
      await expect(review.getByRole('group', { name: 'prior-orders' })).toContainText(
        'Restart on the new revision',
      );
      const path =
        mode === 'refresh' ? '/strategies/refresh' : '/strategies/modules/observer/tags/latest';
      const posted = page.waitForResponse(
        (r) =>
          new URL(r.url()).pathname === path &&
          r.request().method() === (mode === 'refresh' ? 'POST' : 'PUT'),
      );
      const submit = review.getByRole('button', {
        name: mode === 'refresh' ? 'Refresh runtime' : 'Promote to latest',
        exact: true,
      });
      await submit.click();
      const res = await posted;
      const active = await other.read();
      expect(active.running).toBe(true);
      expect(active.strategy.hash).toBe(next);
      expect(active.originId).not.toBe(before.originId);
      expect((await (await request.get(modules + '/observer')).json()).selectedRevisionHash).toBe(
        next,
      );
      expect(await second()).toMatchObject({
        running: false,
        originId: untouched.originId,
        strategy: { hash: untouched.strategy.hash },
      });
      expect(res.status()).toBe(409);
      const receipt = await res.json();
      expect(receipt.error).toBe('refresh_incomplete');
      expect(receipt.details.tagAssigned).toBe(mode === 'tag');
      expect(receipt.details.results).toEqual([
        expect.objectContaining({
          reason: 'refreshed',
          instances: ['prior-orders'],
          hash: next,
          previousHash: before.strategy.hash,
        }),
      ]);
      expect(receipt.details.issues).toEqual([
        expect.objectContaining({
          instance: 'wallet-user',
          stage: 'configuration',
          setting: 'wait',
        }),
      ]);
      const report = review.getByRole('region', { name: 'Refresh outcome' });
      await expect(report).toContainText(
        mode === 'tag' ? 'Tag assigned. Catalog reloaded.' : 'Catalog reloaded.',
      );
      await expect(report.getByRole('link', { name: 'wallet-user' })).toBeVisible();
      await expect(report).toContainText('Check settings');
      await expect(report).toContainText('wait');
      await expect(report).toContainText('prior-orders');
      await expect(report).toContainText(next);
      await expect(submit).toBeDisabled();
      await expect(review.getByText('Runtime refreshed', { exact: true })).toHaveCount(0);
      await report.getByRole('link', { name: 'wallet-user' }).press('Enter');
      await expect(page).toHaveURL(BASE_URL + '/instances?instance=wallet-user');
    },
  );
}

test('TC_026 - assigning a tag only loads other staged modules after a complete manifest review', async ({
  page,
  gateway,
  request,
}) => {
  const modules = gateway.url + '/strategies/modules';
  const source =
    'module.exports={metadata:{name:"new-series-probe",displayName:"Sequence trace",tag:"watch",events:["Trade"]},create:({helpers})=>({onTrade:(_,e)=>helpers.log(e.symbol)})}';
  const headers = { Authorization: 'Bearer ' + gateway.token };
  const payload = { data: { source }, headers, maxRedirects: 0 };
  const preview = await (await request.post(modules + '?preview=true', payload)).json();
  const staged = await request.post(
    modules + '?' + new URLSearchParams({ review: preview.review.key }),
    payload,
  );
  expect(staged.status()).toBe(201);
  const manifest = await (await request.get(gateway.url + '/strategies/registry')).json();
  expect((await request.get(modules + '/new-series-probe')).status()).toBe(404);
  await page.goto(BASE_URL + '/library?module=observer');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Assign tag', exact: true }).click();
  const form = page.getByRole('dialog', { name: 'Assign tag' });
  await form.getByRole('textbox', { name: 'Tag', exact: true }).fill('watch');
  const refresh = form.getByRole('checkbox', { name: 'Refresh matching instances now' });
  await expect(refresh).toBeChecked();
  const changes = form.getByRole('group', { name: 'Catalog changes' });
  await expect(changes).toContainText('new-series-probe');
  await expect(changes).toContainText(preview.module.hash);
  await refresh.uncheck();
  await expect(changes).toHaveCount(0);
  await refresh.check();
  await expect(changes).toContainText(preview.module.hash);
  const put = page.waitForRequest(
    (r) => r.method() === 'PUT' && r.url().endsWith('/observer/tags/watch'),
  );
  await form.getByRole('button', { name: 'Assign tag', exact: true }).click();
  expect((await put).postDataJSON()).toMatchObject({
    registryRevision: manifest.registryRevision,
    refresh: true,
  });
  await expect(form).toBeHidden();
  const after = await (await request.get(modules + '/new-series-probe')).json();
  expect(after.selectedRevisionHash).toBe(preview.module.hash);
  const observed = await (await request.get(modules + '/observer')).json();
  expect(observed.tagAliases.watch).toBe(observed.tagAliases.latest);
});

test('TC_026 - an order link cannot open a replacement after a failed journal refresh', async ({
  page,
  gateway,
  request,
}) => {
  const other = otherOperator(request, gateway);
  const original = await other.read();
  await page.goto(BASE_URL + '/orders');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'BTC-USDT', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Order details' });
  const owner = dialog.getByRole('link', { name: 'prior-orders', exact: true });
  await expect(owner).toBeVisible();
  await expect(dialog.getByText(original.originId)).toBeVisible();
  await page.route(
    (url) => url.pathname === '/orders' && url.searchParams.has('orderId'),
    (route) => route.abort('failed'),
  );
  await other.update(true);
  await dialog.getByRole('button', { name: 'Refresh data' }).click();
  await expect(dialog.getByText(/Order update failed/)).toBeVisible();
  await owner.press('Enter');
  await expect(page.getByRole('heading', { name: 'prior-orders' })).toBeVisible();
  await expect(page.getByText('This name now belongs to a different instance.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Start instance prior-orders' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Edit settings' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Delete instance' })).toHaveCount(0);
  const journal = page.getByRole('link', { name: 'Orders from this definition', exact: true });
  await expect(journal).toHaveAttribute(
    'href',
    '/orders?origin=' + original.originId + '&state=all',
  );
  await journal.click();
  await expect(page.getByText(original.originId)).toBeVisible();
  await expect(page.getByRole('button', { name: 'BTC-USDT', exact: true })).toBeVisible();
  expect(await other.read()).toMatchObject({ running: false, openOrders: 0 });
});

test('TC_026 - an order link keeps its origin across tabs and a later replacement', async ({
  page,
  gateway,
  request,
}) => {
  const other = otherOperator(request, gateway);
  const original = await other.read();
  await page.goto(BASE_URL + '/orders');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'BTC-USDT', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Order details' })
    .getByRole('link', { name: 'prior-orders', exact: true })
    .click();
  await expect(page.getByRole('button', { name: 'Start instance prior-orders' })).toBeEnabled();
  await page.getByRole('link', { name: 'Check orders', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Recent orders' })).toBeVisible();
  await page.getByRole('tab', { name: 'Executions' }).click();
  await expect(page.getByText('No executions recorded')).toBeVisible();
  await other.update(true);
  await page.getByRole('button', { name: 'Refresh instance', exact: true }).click();
  await expect(page.getByText('This name now belongs to a different instance.')).toBeVisible();
  await expect(page.getByRole('link', { name: 'Orders from this definition' })).toHaveAttribute(
    'href',
    '/orders?origin=' + original.originId + '&state=all',
  );
  await page.reload();
  await expect(page.getByText('This name now belongs to a different instance.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Start instance prior-orders' })).toHaveCount(0);
  await page.getByRole('link', { name: 'All instances', exact: true }).click();
  await page.getByRole('link', { name: 'prior-orders', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Start instance prior-orders' })).toBeEnabled();
});

test('TC_026 - the first instance review cannot switch the selected order origin', async ({
  page,
  gateway,
  request,
}) => {
  const other = otherOperator(request, gateway);
  await page.goto(BASE_URL + '/instances');
  await grant(page, gateway.token);
  const begin = page.getByRole('button', { name: 'Start instance prior-orders', exact: true });
  await expect(begin).toBeEnabled();
  let replaced = false;
  await page.route('**/strategy/instances/prior-orders', async (route) => {
    if (!replaced && route.request().method() === 'GET') {
      replaced = true;
      await other.update(true);
    }
    await route.fallback();
  });
  await begin.click();
  const dialog = page.getByRole('dialog', { name: 'Start instance', exact: true });
  await expect(dialog.getByText('This name now belongs to a different instance.')).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'Start instance', exact: true })).toBeDisabled();
  expect(replaced).toBe(true);
  expect((await other.read()).running).toBe(false);
});

for (const reading of ['keyboard focus', 'the original JSON draft', 'the restored draft'] as const)
  test(
    'TC_026 - an origin change while reading preserves ' + reading,
    async ({ page, request, gateway }) => {
      const other = otherOperator(request, gateway);
      const orig = await other.read();
      await page.clock.install();
      await page.goto(BASE_URL + '/instances?instance=prior-orders&origin=' + orig.originId);
      await grant(page, gateway.token);
      const editor = page.getByRole('dialog', { name: 'Edit instance' });
      const text = editor.getByRole('textbox', { name: 'Instance specification' });
      const draft = reading !== 'keyboard focus';
      const raw = '{"id":"prior-orders","unfinished":';
      if (draft) {
        await page.getByRole('button', { name: 'Edit settings' }).click();
        if (reading === 'the restored draft') {
          await editor.getByRole('tab', { name: 'Guided form' }).click();
          const field = editor.getByRole('textbox', { name: 'Log prefix' });
          await field.fill('unfinished original');
          await page.reload();
          await expect(field).toHaveValue('unfinished original');
          await editor.getByRole('tab', { name: 'JSON spec' }).click();
        }
        await editor.getByRole('button', { name: 'Use plain text' }).click();
        await text.fill(raw);
      } else {
        const tab = page.getByRole('tab', { name: 'Executions' });
        await tab.focus();
        await tab.press('Enter');
        await expect(tab).toBeFocused();
      }
      await other.update(true);
      const check = page.waitForResponse(
        (resp) =>
          new URL(resp.url()).pathname === '/strategy/instances/prior-orders' &&
          resp.request().method() === 'GET',
      );
      await page.clock.fastForward(5300);
      expect((await (await check).json()).originId).not.toBe(orig.originId);
      await expect(page.getByText('This name now belongs to a different instance.')).toBeAttached();
      if (draft) {
        await expect(text).toHaveValue(raw);
        await expect(text).toBeFocused();
        await page.keyboard.press('Escape');
        const discard = page.getByRole('dialog', { name: 'Unsaved changes' });
        await expect(discard.getByRole('button', { name: 'Keep editing' })).toBeFocused();
        await discard.getByRole('button', { name: 'Discard changes' }).click();
        await expect(editor).toBeHidden();
      } else {
        await expect(page.getByRole('link', { name: 'Orders from this definition' })).toBeFocused();
      }
      await expect(page.getByRole('button', { name: 'Edit settings' })).toHaveCount(0);
      expect((await other.read()).running).toBe(false);
    },
  );

test('TC_026 - replacing a definition from an order link keeps the review until the save ends', async ({
  page,
  request,
  gateway,
}) => {
  const other = otherOperator(request, gateway);
  const orig = await other.read();
  await page.goto(BASE_URL + '/instances?instance=prior-orders&origin=' + orig.originId);
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Edit settings' }).click();
  const editor = page.getByRole('dialog', { name: 'Edit instance' });
  await editor.getByRole('tab', { name: 'Guided form' }).click();
  await editor.getByRole('checkbox', { name: 'ETH-USDT' }).check();
  await editor.getByRole('button', { name: 'Review instance' }).click();
  const confirm = page.getByRole('dialog', { name: 'Review instance' });
  await expect(confirm.getByText('New order origin')).toBeVisible();
  let release!: () => void, arrival!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  const pending = new Promise<void>((resolve) => {
    arrival = resolve;
  });
  let sent = 0;
  page.on('request', (req) => {
    if (req.method() === 'PUT') sent++;
  });
  await page.route('**/providers', async (route) => {
    if (route.request().method() === 'GET' && sent) {
      arrival();
      await wait;
    }
    await route.fallback();
  });
  try {
    const read = page.waitForResponse(
      (r) =>
        new URL(r.url()).pathname === '/strategy/instances/prior-orders' &&
        r.request().method() === 'GET' &&
        sent === 1,
    );
    await confirm.getByRole('button', { name: 'Save settings' }).click();
    await pending;
    expect((await (await read).json()).originId).not.toBe(orig.originId);
    await expect(page.getByText('This name now belongs to a different instance.')).toBeAttached();
    await expect(confirm).toBeVisible();
  } finally {
    release();
  }
  await expect(confirm).toBeHidden();
  await expect(editor).toBeHidden();
  await expect(page).toHaveURL(BASE_URL + '/instances?instance=prior-orders');
  await expect(page.getByRole('button', { name: 'Start instance prior-orders' })).toBeVisible();
  await page.reload();
  await expect(page.getByRole('button', { name: 'Edit settings' })).toBeVisible();
  await expect(editor).toHaveCount(0);
  expect(sent).toBe(1);
});
