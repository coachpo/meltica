import { gzipSync } from 'node:zlib';
import { barrier } from '../scripts/testing/barrier';
import { test, expect, BASE_URL, grant } from './test-helpers';

test('TC_025 - recording continues across routes and must be stopped explicitly', async ({
  page,
  gateway,
}) => {
  await page.goto(BASE_URL + '/markets/archive?key=okx:SPOT:X-Y&feed=trades');
  await grant(page, gateway.token);
  const stage = page.getByRole('button', { name: 'Start recording' });
  await stage.click();
  const confirm = page.getByRole('dialog', { name: 'Start recording' });
  await expect(confirm.getByText('okx:SPOT:X-Y')).toBeVisible();
  await confirm.getByRole('button', { name: 'Start recording' }).click();
  await expect(confirm).toBeHidden();
  await expect(page.getByText('streaming', { exact: true }).first()).toBeVisible({
    timeout: 10000,
  });
  await page.getByRole('link', { name: 'Simulations', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Simulations', exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'Market data', exact: true }).click();
  await page.getByRole('link', { name: 'Local archive' }).click();
  const jump = page.getByRole('link', { name: /Active tasks.*1/ });
  await expect(jump).toBeVisible();
  await jump.press('Enter');
  await expect(page).toHaveURL(BASE_URL + '/markets/archive#collection-tasks');
  await expect(page.getByRole('heading', { name: 'Active tasks' })).toBeInViewport();
  await expect(page.getByRole('region', { name: 'Active tasks' })).toBeFocused();
  const active = page.getByRole('table', { name: 'Active tasks' });
  await expect(active).toContainText('okx:SPOT:X-Y');
  await expect(page.getByRole('table', { name: 'Saved data' })).toContainText('okx:SPOT:X-Y', {
    timeout: 10000,
  });
  await active.getByRole('button', { name: 'Stop recording' }).press('Enter');
  await page
    .getByRole('dialog', { name: 'Stop recording' })
    .getByRole('button', { name: 'Stop recording' })
    .click();
  await expect(active).toBeHidden({ timeout: 10000 });
  await expect(page.getByRole('region', { name: 'Active tasks' })).toBeFocused();
  await page.getByRole('link', { name: 'Inspect range' }).click();
  await expect(page.getByRole('table', { name: 'Archived observations' })).toContainText('fixture');
  // Stream edges cannot prove a full first and last millisecond.
  await expect(page.getByRole('table', { name: 'Unverified intervals' })).toBeVisible();
  let release!: () => void;
  const wait = new Promise<void>((r) => {
    release = r;
  });
  const path = '/markets/replay';
  await page.route(
    (url) => url.pathname === path,
    async (route) => {
      const url = new URL(route.request().url());
      const exported = await route.fetch({ url: gateway.url + path + url.search, maxRedirects: 0 });
      await wait;
      await route.fulfill({ response: exported });
    },
  );
  const held = page.waitForRequest((r) => new URL(r.url()).pathname === path);
  const completed = page.waitForResponse((r) => new URL(r.url()).pathname === path);
  let downloads = 0;
  page.on('download', () => downloads++);
  await page.getByRole('button', { name: 'Export replay · NDJSON' }).click();
  await held;
  await page.getByRole('link', { name: 'Simulations', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Simulations', exact: true })).toBeVisible();
  release();
  const result = await completed;
  expect(result.status()).toBe(200);
  await result.finished();
  await page.evaluate(
    () =>
      new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      ),
  );
  expect(downloads).toBe(0);
  expect(await page.getByText(/Replay (export ready|download requested)/).count()).toBe(0);
});

test('TC_025 - a catalog failure is recoverable without showing stale quotes as current', async ({
  page,
}) => {
  await page.route(
    (url) => url.pathname === '/markets/instruments',
    async (route) => {
      await route.fulfill({
        status: 400,
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: { error: 'fixture outage' },
      });
    },
  );
  await page.goto(BASE_URL + '/markets');
  await expect(page.getByText('Instrument catalog unavailable')).toBeVisible();
  await expect(page.getByText('fixture outage')).toBeVisible();
  await expect(page.getByRole('table', { name: 'Public instruments' })).toHaveCount(0);
  await page.unrouteAll({ behavior: 'wait' });
  await page.getByRole('button', { name: 'Retry request', exact: true }).click();
  await expect(page.getByRole('table', { name: 'Public instruments' })).toContainText('X-Y');
  await expect(page.getByText('fixture outage')).toHaveCount(0);
});

test('TC_025 - discover a market inside a new backtest without losing the selected revision', async ({
  page,
  gateway,
  request,
}) => {
  let empty = true;
  await page.route(
    (url) => url.pathname === '/markets/instruments',
    async (route) => {
      if (!empty) return route.fallback();
      return route.fulfill({
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: { items: [], total: 0 },
      });
    },
  );
  const registry = await (await request.get(gateway.url + '/strategies/registry')).json();
  const pin = 'samples@' + registry.registry.samples.tags.latest;
  await page.goto(BASE_URL + '/lab?' + new URLSearchParams({ mode: 'backtest', strategy: pin }));
  await grant(page, gateway.token);
  const choice = page.getByRole('button', { name: 'Choose an instrument' });
  await choice.click();
  const picker = page.getByRole('dialog', { name: 'Choose an instrument' });
  await expect(picker.getByText('No active listings in this catalog.')).toBeVisible();
  await expect(picker.getByRole('button', { name: 'Discover instruments' })).toHaveCount(1);
  await expect(picker.getByRole('button', { name: 'Next page' })).toHaveCount(0);
  await picker.getByRole('button', { name: 'Discover instruments' }).click();
  const open = page.getByRole('dialog', { name: 'Discover instruments' });
  empty = false;
  await open.getByRole('button', { name: 'Update catalog' }).click();
  await expect(open).toBeHidden();
  await expect(picker.getByRole('button', { name: 'Discover instruments' })).toBeFocused();
  await picker.getByRole('button', { name: 'Inspect okx:SPOT:X-Y' }).click();
  await expect(picker).toBeHidden();
  await expect(page.getByRole('button', { name: 'Access · token set' })).toBeVisible();
  await expect(page).toHaveURL(/strategy=samples/);
  await expect(page.getByRole('combobox', { name: 'Pinned strategy revision' })).toHaveValue(pin);
});

test('TC_025 - changing feed keeps the chosen pin; Escape closes only the discovery step', async ({
  page,
  gateway,
  request,
}) => {
  const registry = await (await request.get(gateway.url + '/strategies/registry')).json();
  const initial = 'observer@' + registry.registry.observer.tags.latest;
  const selected = 'samples@' + registry.registry.samples.tags.latest;
  await page.goto(
    BASE_URL +
      '/lab?' +
      new URLSearchParams({
        mode: 'backtest',
        key: 'okx:SPOT:X-Y',
        feed: 'trades',
        strategy: initial,
      }),
  );
  const pin = page.getByRole('combobox', { name: 'Pinned strategy revision' });
  await expect(pin).toHaveValue(initial);
  await pin.selectOption(selected);
  const size = page.getByRole('textbox', { name: 'Order size' });
  await size.fill('1.23');
  await page.getByRole('combobox', { name: 'Feed', exact: true }).selectOption('1m');
  await expect(page).toHaveURL(/feed=1m/);
  await expect(pin).toHaveValue(selected);
  await expect(size).toHaveValue('1.23');
  const change = page.getByRole('button', { name: 'Change instrument' });
  await change.click();
  const picker = page.getByRole('dialog', { name: 'Choose an instrument' });
  const search = picker.getByRole('searchbox');
  await search.fill('X-Y');
  await picker.getByRole('combobox', { name: 'API market' }).selectOption('CM');
  const trigger = picker.getByRole('button', { name: 'Discover instruments' });
  await trigger.click();
  const step = page.getByRole('dialog', { name: 'Discover instruments' });
  await expect(step.getByRole('combobox', { name: 'Exchange' })).toHaveValue('binance');
  await expect(step.getByRole('combobox', { name: 'API market' })).toHaveValue('CM');
  await page.keyboard.press('Escape');
  await expect(step).toBeHidden();
  await expect(picker).toBeVisible();
  await expect(search).toHaveValue('X-Y');
  await expect(trigger).toBeFocused();
  await picker.getByRole('button', { name: 'Clear filters' }).press('Enter');
  await expect(search).toBeFocused();
  await picker.getByRole('button', { name: 'Inspect okx:SPOT:X-Y' }).click();
  await expect(picker).toBeHidden();
  await expect(pin).toHaveValue(selected);
  await expect(size).toHaveValue('1.23');
  await change.click();
  await picker.getByRole('button', { name: 'Inspect okx:MARGIN:X-Y' }).click();
  await expect(
    page.getByText('This product has no local execution model.', { exact: false }),
  ).toBeVisible();
  await change.click();
  await picker.getByRole('button', { name: 'Inspect okx:SPOT:X-Y' }).click();
  await expect(pin).toHaveValue(selected);
  await page.reload();
  await expect(pin).toHaveValue(selected);
});

test('TC_025 - keep keyboard focus and the dismiss target stable as the instrument arrives', async ({
  page,
}) => {
  await page.setViewportSize({ width: 768, height: 1024 });
  let release!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route(
    (u) => u.pathname === '/markets/instrument',
    async (route) => {
      await wait;
      await route.fallback();
    },
  );
  await page.goto(BASE_URL + '/markets');
  const trigger = page.getByRole('button', { name: 'Inspect okx:SPOT:X-Y' });
  await trigger.press('Enter');
  const panel = page.getByRole('dialog');
  const close = panel.getByRole('button', { name: 'Close dialog' });
  let waiting;
  try {
    await expect(close).toBeFocused();
    waiting = await close.boundingBox();
    await expect(panel).toContainText('Loading instrument');
  } finally {
    release();
  }
  await expect(panel.getByRole('button', { name: 'Copy instrument key' })).toBeVisible();
  const ready = await close.boundingBox();
  expect(Math.abs(waiting!.y - ready!.y)).toBeLessThanOrEqual(2);
  await expect(close).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(trigger).toBeFocused();
});

test('TC_025 - catalog paging keeps its target through a delayed page and returns to a smaller list', async ({
  page,
  request,
  gateway,
}) => {
  const path = '/markets/instruments';
  const response = await request.get(gateway.url + path + '?segment=SPOT&q=X-Y', {
    maxRedirects: 0,
  });
  expect(response.status()).toBe(200);
  const {
    items: [sample],
  } = await response.json();
  expect(sample.key).toBe('okx:SPOT:X-Y');
  const instruments = Array.from({ length: 26 }, (_, i) => {
    const nativeId = 'X-Y' + String(i).padStart(2, '0');
    return {
      ...sample,
      nativeId,
      quote: 'Y' + String(i).padStart(2, '0'),
      key: 'okx:SPOT:' + nativeId,
    };
  });
  const held = barrier(),
    started = barrier();
  let total = 26;
  await page.route(
    (url) => url.pathname === path,
    async (route) => {
      const params = new URL(route.request().url()).searchParams;
      if (params.get('q') !== 'X-Y') return route.fallback();
      const offset = Number(params.get('offset'));
      const limit = Number(params.get('limit') ?? 50);
      if (offset && total === 26) {
        started.release();
        await held.ready;
      }
      await route.fulfill({
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: { items: instruments.slice(offset, Math.min(total, offset + limit)), total },
      });
    },
  );
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(BASE_URL + '/markets');
  const search = page.getByRole('searchbox', { name: 'Exchange instrument ID' });
  await search.fill('X-Y');
  await search.press('Enter');
  const next = page.getByRole('button', { name: 'Next page' });
  const first = page.getByRole('button', { name: 'Inspect okx:SPOT:X-Y00' });
  const last = page.getByRole('button', { name: 'Inspect okx:SPOT:X-Y25' });
  await expect(first).toBeVisible();
  const size = page.getByRole('combobox', { name: 'Rows', exact: true });
  await size.selectOption('50');
  await expect(page.getByText('1–26 of 26')).toBeVisible();
  const inspect = page.getByRole('button', { name: 'Inspect okx:SPOT:X-Y08' });
  await inspect.evaluate((el) => el.scrollIntoView({ block: 'center' }));
  await inspect.focus();
  await expect(inspect).toBeInViewport({ ratio: 1 });
  for (const [width, height] of [
    [768, 1024],
    [1440, 900],
    [390, 844],
  ]) {
    await page.setViewportSize({ width, height });
    await expect(inspect).toBeFocused();
    await expect(inspect).toBeInViewport({ ratio: 1 });
    await expect
      .poll(() =>
        inspect.evaluate((el) => {
          const rect = el.getBoundingClientRect();
          return [rect.top + 2, rect.bottom - 2].every((y) =>
            el.contains(document.elementFromPoint(rect.x + rect.width / 2, y)),
          );
        }),
      )
      .toBe(true);
  }
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(inspect).toBeInViewport({ ratio: 1 });
  await inspect.press('Enter');
  const dialog = page.getByRole('dialog');
  await expect(dialog.getByRole('button', { name: 'Close dialog' })).toBeFocused();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(dialog).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(inspect).toBeFocused();
  await expect(inspect).toBeInViewport({ ratio: 1 });
  // A row deliberately scrolled behind the mobile header is not a
  // visible anchor even if its coordinates are inside the viewport.
  // Wait for this scroll to be presented before rotating. Reading a
  // rect immediately after scrollBy sees a position that may never
  // be rendered: the browser can coalesce its scroll with the resize.
  const behindRail = await inspect.evaluate(async (el) => {
    await new Promise<void>((resolve) => {
      window.addEventListener('scroll', () => requestAnimationFrame(() => resolve()), {
        once: true,
      });
      window.scrollBy(0, el.getBoundingClientRect().top - 3);
    });
    const box = el.getBoundingClientRect();
    return !!document
      .elementFromPoint(box.x + box.width / 2, box.y + box.height / 2)
      ?.closest('header');
  });
  expect(behindRail).toBe(true);
  const hittable = () =>
    inspect.evaluate((el) => {
      const rect = el.getBoundingClientRect();
      return el.contains(
        document.elementFromPoint(rect.x + rect.width / 2, rect.top + rect.height / 2),
      );
    });
  await expect.poll(hittable).toBe(false);
  await page.setViewportSize({ width: 768, height: 1024 });
  await expect(inspect).not.toBeInViewport();
  await page.evaluate(() => window.scrollTo(0, 0));
  await expect(inspect).not.toBeInViewport();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.getByRole('heading', { name: 'Market data', exact: true })).toBeInViewport();
  const returnToControls = page.getByRole('button', { name: 'Back to page controls' });
  await expect(returnToControls).toBeVisible();
  await returnToControls.press('Enter');
  await expect(size).toBeFocused();
  await expect(size).toBeInViewport();
  await size.selectOption('25');
  await expect(page.getByText('1–25 of 26')).toBeVisible();
  await next.focus();
  await next.press('Enter');
  try {
    await started.ready;
    await expect(next).toBeFocused();
    await expect(next).toBeDisabled();
    await expect(first).toHaveCount(0);
    await expect(page.getByText('26–26 of 26')).toHaveCount(0);
  } finally {
    held.release();
  }
  await expect(last).toBeVisible();
  await expect(next).toBeFocused();
  await expect(next).toBeDisabled();
  await expect(page.getByText('26–26 of 26')).toBeVisible();
  total = 1;
  await page.getByRole('button', { name: 'Refresh data', exact: true }).click();
  await expect(page.getByText('This page has no results.')).toBeVisible();
  await expect(page.getByText('No instruments match these filters.')).toHaveCount(0);
  await expect(page.getByText('1–1 of 1')).toHaveCount(0);
  await search.fill('draft');
  await page.getByRole('button', { name: 'First page' }).press('Enter');
  await expect(page.getByText('1–1 of 1')).toBeVisible();
  await expect(first).toBeVisible();
  await expect(last).toHaveCount(0);
  await expect(search).toHaveValue('draft');
});

// Both catalog endpoints return the full definition with the gateway's
// observation time. Model a refresh by another tab while a view is open.
for (const surface of ['catalog', 'archive', 'paper']) {
  test(
    'TC_025 - selecting newer terms for the same instrument cannot restore old actions: ' + surface,
    async ({ page, request, gateway }) => {
      const key = 'okx:SPOT:X-Y';
      const query = 'key=' + encodeURIComponent(key);
      const response = await request.get(gateway.url + '/markets/instrument?' + query, {
        maxRedirects: 0,
      });
      expect(response.ok()).toBe(true);
      const live = await response.json();
      const retired = {
        ...live,
        observedAt: live.observedAt + 1,
        retainedTermsAt: live.observedAt,
        listed: false,
      };
      const headers = { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin };
      let updated = false;
      const mutations: string[] = [];
      page.on('request', (req) => {
        if (req.method() === 'POST') mutations.push(new URL(req.url()).pathname);
      });
      await page.route(
        (url) => url.pathname === '/markets/instruments',
        async (route) => {
          if (!updated) return route.fallback();
          const items =
            new URL(route.request().url()).searchParams.get('retired') === 'true' ? [retired] : [];
          await route.fulfill({ headers, json: { items, total: items.length } });
        },
      );
      await page.route(
        (url) => url.pathname === '/markets/instrument' && url.searchParams.get('key') === key,
        (route) => route.fulfill({ headers, json: updated ? retired : live }),
      );
      const main = page.getByRole('main');
      const dialog = page.getByRole('dialog');
      const pick = page.getByRole('button', { name: 'Inspect ' + key });
      if (surface === 'catalog') {
        await page.goto(BASE_URL + '/markets');
        await pick.click();
        await expect(dialog.getByRole('link', { name: 'Paper trade' })).toBeVisible();
        await page.keyboard.press('Escape');
        await expect(dialog).toBeHidden();
        updated = true;
      } else {
        const path = surface === 'archive' ? '/markets/archive?' : '/lab?mode=paper&';
        await page.goto(BASE_URL + path + query + '&feed=trades');
        await expect(main.getByText('Listed', { exact: true })).toBeVisible();
        updated = true;
        await main.getByRole('button', { name: 'Change instrument' }).click();
      }
      const selection = page.url();
      const scope = surface === 'catalog' ? main : dialog;
      await scope.getByRole('checkbox', { name: 'Include delisted instruments' }).check();
      await expect(scope.getByRole('row', { name: /Inspect okx:SPOT:X-Y/ })).toContainText(
        'Delisted',
      );
      await pick.click();
      if (surface === 'catalog') {
        await expect(dialog.getByText('Delisted', { exact: true })).toBeVisible();
        await expect(dialog.getByRole('link', { name: 'Paper trade' })).toHaveCount(0);
        await expect(dialog.getByRole('link', { name: 'Backtest' })).toBeVisible();
        const value = (label: string) => dialog.getByText(label, { exact: true }).locator('..');
        await expect(value('Terms observed').locator('time')).toHaveAttribute(
          'datetime',
          new Date(live.observedAt).toISOString(),
        );
        await expect(value('Absent from catalog').locator('time')).toHaveAttribute(
          'datetime',
          new Date(retired.observedAt).toISOString(),
        );
      } else {
        await expect(dialog).toBeHidden();
        await expect(page).toHaveURL(selection);
        await expect(main.getByText('Delisted', { exact: true })).toBeVisible();
        await expect(
          main.getByRole('button', {
            name: surface === 'archive' ? 'Start recording' : 'Review simulation',
          }),
        ).toBeDisabled();
      }
      expect(mutations).toEqual([]);
    },
  );
}

test('TC_025 - a delisted backtest never uses the catalog check as a missing terms date', async ({
  page,
  request,
  gateway,
}) => {
  const key = 'okx:SPOT:X-Y';
  const query = 'key=' + encodeURIComponent(key);
  const response = await request.get(gateway.url + '/markets/instrument?' + query, {
    maxRedirects: 0,
  });
  expect(response.ok()).toBe(true);
  const original = await response.json();
  const checked = original.observedAt + 500;
  const writes: string[] = [];
  page.on('request', (req) => {
    if (req.method() === 'POST') writes.push(new URL(req.url()).pathname);
  });
  await page.route(
    (url) => url.pathname === '/markets/instrument' && url.searchParams.get('key') === key,
    (route) =>
      route.fulfill({
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: { ...original, observedAt: checked, listed: false },
      }),
  );
  await page.goto(
    BASE_URL + '/lab?mode=backtest&' + query + '&feed=1m&from=1767225600000&to=1767226800000',
  );
  await grant(page, gateway.token);
  const script = page.getByRole('combobox', { name: 'Pinned strategy revision' });
  const selected = await script
    .getByRole('option', { name: /samples .*Latest/ })
    .getAttribute('value');
  await script.selectOption(selected!);
  await page.getByRole('textbox', { name: 'Lookback window' }).fill('2');
  await page.getByRole('textbox', { name: 'Order size' }).fill('0.2');
  await page.getByRole('textbox', { name: 'Cooldown' }).fill('0s');
  await page.getByRole('button', { name: 'Review simulation' }).click();
  const dialog = page.getByRole('dialog', { name: 'Run a backtest?' });
  await expect(dialog.getByText('Terms observed', { exact: true }).locator('..')).toContainText(
    'Not reported',
  );
  await expect(
    dialog.getByText('Absent from catalog', { exact: true }).locator('..').locator('time'),
  ).toHaveAttribute('datetime', new Date(checked).toISOString());
  const payload = JSON.parse(await dialog.locator('pre').innerText());
  expect(payload.observedAt).toBe(checked);
  expect(payload).not.toHaveProperty('retainedTermsAt');
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  expect(writes).toEqual([]);
});

test('TC_025 - a replay for another period or a truncated stream never starts a download', async ({
  page,
  request,
  gateway,
}) => {
  const market = { key: 'okx:SPOT:X-Y', feed: '1m' };
  const from = Date.UTC(2026, 0, 1);
  const params = new URLSearchParams({ ...market, from: String(from), to: String(from + 60000) });
  const reply = await request.get(gateway.url + '/markets/replay?' + params, { maxRedirects: 0 });
  expect(reply.ok()).toBe(true);
  const shorter = await reply.text();
  expect(JSON.parse(shorter.trimEnd().split('\n').at(-1)!)).toEqual({ complete: true });
  const downloads: string[] = [];
  page.on('download', (file) => downloads.push(file.suggestedFilename()));
  let attempts = 0;
  await page.route(
    (url) => url.pathname === '/markets/replay',
    (route) => {
      attempts++;
      if (attempts > 2) return route.fallback();
      return route.fulfill({
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        contentType: 'application/x-ndjson',
        body: attempts === 1 ? shorter : shorter.trimEnd().slice(0, -2),
      });
    },
  );
  const to = from + 120000;
  params.set('to', String(to));
  await page.goto(BASE_URL + '/markets/archive?' + params);
  const send = page.getByRole('button', { name: 'Export replay · NDJSON' });
  await page.setViewportSize({ width: 768, height: 780 });
  await send.focus();
  await send.evaluate((button) =>
    window.scrollBy(0, button.getBoundingClientRect().bottom + 3 - innerHeight),
  );
  await expect(send).toBeInViewport({ ratio: 1 });
  await page.keyboard.press('Enter');
  await expect(page.getByText('Replay metadata', { exact: false })).toBeInViewport({ ratio: 1 });
  await expect(send).toBeFocused();
  await expect(send).toBeInViewport({ ratio: 1 });
  expect(downloads).toEqual([]);
  await send.click();
  await expect(page.getByText('Replay was interrupted.', { exact: true })).toBeVisible();
  expect(downloads).toEqual([]);
  const verified = page.waitForEvent('download');
  await send.click();
  const stream = await (await verified).createReadStream();
  let text = '';
  for await (const part of stream) text += part;
  const rows = text
    .trimEnd()
    .split('\n')
    .map((line) => JSON.parse(line));
  expect(rows[0].window).toEqual({ ...market, from, to });
  expect(rows[0].gaps).toEqual([{ from, to }]);
  expect(rows[1]).toEqual({ gap: { from, to } });
  expect(rows.at(-1)).toEqual({ complete: true });
  await expect(page.getByText('Cannot export replay')).toHaveCount(0);
  expect(attempts).toBe(3);
  expect(downloads).toHaveLength(1);
});

test('TC_025 - a pending replay belongs to the range even when the next batch fails', async ({
  page,
  request,
  gateway,
}) => {
  const market = { key: 'okx:SPOT:X-Y', feed: '1m' };
  const from = Date.UTC(2026, 0, 1);
  const target = { ...market, from, to: from + 180000 };
  const submitted = await request.post(gateway.url + '/markets/history', {
    headers: { Authorization: 'Bearer ' + gateway.token },
    data: target,
    maxRedirects: 0,
  });
  expect(submitted.status()).toBe(202);
  const { id } = await submitted.json();
  await expect
    .poll(async () => {
      const response = await request.get(gateway.url + '/markets/jobs', { maxRedirects: 0 });
      const { jobs } = await response.json();
      return jobs.find((job: { id: string }) => job.id === id)?.state;
    })
    .toBe('complete');
  const held = barrier(),
    release = barrier(),
    paging = barrier(),
    finish = barrier();
  let requests = 0,
    downloads = 0;
  page.on('download', () => downloads++);
  await page.route(
    (url) => url.pathname === '/markets/events',
    async (route) => {
      const url = new URL(route.request().url());
      if (url.searchParams.has('cursorTime')) {
        paging.release();
        await finish.ready;
        return route.fulfill({
          status: 400,
          headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
          json: { error: 'Second batch interrupted' },
        });
      }
      // Reduce the gateway page size without changing the range or the replay.
      url.searchParams.set('limit', '2');
      const pageData = await route.fetch({
        url: gateway.url + url.pathname + url.search,
        maxRedirects: 0,
      });
      expect(pageData.ok()).toBe(true);
      await route.fulfill({ response: pageData });
    },
  );
  await page.route(
    (url) => url.pathname === '/markets/replay',
    async (route) => {
      requests++;
      held.release();
      await release.ready;
      await route.fallback();
    },
  );
  try {
    await page.goto(
      BASE_URL +
        '/markets/archive?' +
        new URLSearchParams({ ...market, from: String(from), to: String(target.to) }),
    );
    const previous = page.getByRole('button', { name: 'Previous batch' });
    const next = page.getByRole('button', { name: 'Next batch' });
    const pending = page.getByRole('button', { name: 'Preparing replay…' });
    await page.getByRole('button', { name: 'Export replay · NDJSON' }).click();
    await held.ready;
    await next.click();
    await paging.ready;
    await expect(previous).toBeEnabled();
    await expect(next).toBeDisabled();
    await expect(pending).toBeDisabled();
    await expect(page.getByText('Batch 2', { exact: true })).toBeVisible();
    finish.release();
    await expect(page.getByText('Second batch interrupted')).toBeVisible();
    await expect(previous).toBeEnabled();
    await expect(next).toBeDisabled();
    await expect(pending).toBeDisabled();
    const got = page.waitForEvent('download');
    release.release();
    const stream = await (await got).createReadStream();
    const chunks: Buffer[] = [];
    for await (const chunk of stream) chunks.push(chunk);
    const rows = Buffer.concat(chunks)
      .toString('utf8')
      .trimEnd()
      .split('\n')
      .map((line) => JSON.parse(line));
    expect(rows[0].window).toEqual(target);
    expect(rows[0].gaps).toEqual([]);
    expect(rows.slice(1, -1).map((row) => row.point.time)).toEqual([
      from,
      from + 60000,
      from + 120000,
    ]);
    expect(rows.at(-1)).toEqual({ complete: true });
    await previous.click();
    await expect(page.getByText('Batch 1', { exact: true })).toBeVisible();
    await expect(next).toBeEnabled();
    await expect(page.getByText('Second batch interrupted')).toHaveCount(0);
    expect(requests).toBe(1);
    expect(downloads).toBe(1);
  } finally {
    release.release();
    finish.release();
  }
});

test('TC_025 - new gaps in a replay displace the earlier complete reading before a fresh query returns', async ({
  page,
}) => {
  const key = 'okx:SPOT:X-Y';
  const from = Date.UTC(2026, 0, 1);
  const window = { key, feed: 'trades', from, to: from + 1000 };
  const held = barrier(),
    release = barrier();
  let reads = 0;
  await page.route(
    (url) => url.pathname === '/markets/events',
    async (route) => {
      if (++reads === 1) {
        return route.fulfill({
          headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
          json: { ...window, gaps: [], items: [] },
        });
      }
      held.release();
      await release.ready;
      return route.fallback();
    },
  );
  try {
    await page.goto(
      BASE_URL +
        '/markets/archive?' +
        new URLSearchParams({ key, feed: window.feed, from: String(from), to: String(window.to) }),
    );
    const known = page.getByText('The archive reports no gaps for this range.');
    await expect(known).toBeVisible();
    const got = page.waitForEvent('download');
    const send = page.getByRole('button', { name: 'Export replay · NDJSON' });
    await send.press('Enter');
    await got;
    await held.ready;
    await expect(known).toHaveCount(0);
    await expect(send).toBeFocused();
    await expect(send).toBeDisabled();
    await expect(page.getByRole('region', { name: 'Notifications' })).toContainText(
      'Unverified intervals in file: 1',
    );
    release.release();
    await expect(page.getByText('Unverified intervals: 1', { exact: true })).toBeVisible();
    await expect(known).toHaveCount(0);
    await expect(send).toBeEnabled();
    await expect(send).toBeFocused();
  } finally {
    release.release();
  }
});

test('TC_025 - reject damaged compressed replay and download only verified NDJSON', async ({
  page,
  request,
  gateway,
}) => {
  const from = Date.UTC(2026, 0, 1);
  const params = new URLSearchParams({
    key: 'okx:SPOT:X-Y',
    feed: '1m',
    from: String(from),
    to: String(from + 120000),
  });
  const path = '/markets/replay';
  const original = await request.get(gateway.url + path + '?' + params, { maxRedirects: 0 });
  expect(original.status()).toBe(200);
  expect(original.headers()['content-type']).toBe('application/x-ndjson');
  const bytes = await original.body();
  const invalid = gzipSync(bytes).subarray(0, -1);
  const downloads: string[] = [];
  page.on('download', (file) => downloads.push(file.suggestedFilename()));
  await page.route(
    (url) => url.pathname === path,
    (route) =>
      route.fulfill({
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        contentType: 'application/gzip',
        body: invalid,
      }),
    { times: 1 },
  );
  await page.goto(BASE_URL + '/markets/archive?' + params);
  const button = page.getByRole('button', { name: 'Export replay · NDJSON' });
  await button.click();
  await expect(
    page.getByText('Unable to read the compressed response.', { exact: true }),
  ).toBeVisible();
  expect(downloads).toEqual([]);

  const response = page.waitForResponse((r) => new URL(r.url()).pathname === path);
  const pending = page.waitForEvent('download');
  await button.press('Enter');
  const res = await response;
  expect(res.headers()['content-type']).toBe('application/gzip');
  expect(res.headers()['content-encoding']).toBeUndefined();
  const file = await pending;
  expect(file.suggestedFilename()).toMatch(/\.ndjson$/);
  const parts: Buffer[] = [];
  for await (const part of await file.createReadStream()) parts.push(part);
  expect(Buffer.concat(parts)).toEqual(bytes);
  expect(downloads).toHaveLength(1);
  await expect(page.getByText('Cannot export replay')).toHaveCount(0);
});
