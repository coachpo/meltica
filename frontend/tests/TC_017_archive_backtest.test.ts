import { gzipSync } from 'node:zlib';
import { localReport } from '../src/mocks/simulations';
import { test, expect, grant, BASE_URL } from './test-helpers';
import type { Page, Locator } from '@playwright/test';
import { simulationSchema } from '../src/lib/api/simulations';

async function setUTC(field: Locator, stamp: string) {
  const [day, clock] = stamp.split('T');
  await field.getByLabel('Date').fill(day);
  await field.getByLabel('Time').fill(clock);
}

async function readReport(page: Page) {
  const pending = page.waitForEvent('download');
  await page.getByRole('button', { name: 'Export snapshot' }).click();
  const file = await pending;
  const stream = await file.createReadStream();
  const parts: Buffer[] = [];
  for await (const part of stream) parts.push(part);
  return simulationSchema.parse(JSON.parse(Buffer.concat(parts).toString('utf8')));
}

test('TC_017 - discover a scoped listing, fill an archive gap and verify a reproducible backtest against its report', async ({
  page,
  gateway,
}) => {
  await page.goto(BASE_URL + '/markets');
  await grant(page, gateway.token);
  const instrument = page.getByRole('button', { name: 'Inspect okx:MARGIN:X-Y' });
  await instrument.click();
  const detail = page.getByRole('dialog', { name: 'X-Y' });
  await expect(detail.getByText('Market data only')).toBeVisible();
  await expect(detail.getByRole('link', { name: 'Backtest' })).toHaveCount(0);
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: 'Discover instruments' }).click();
  await page.getByRole('button', { name: 'Update catalog' }).click();
  await expect(page.getByRole('dialog', { name: 'Discover instruments' })).toBeHidden();
  await expect(page.getByRole('combobox', { name: 'API market' })).toHaveValue('SPOT');
  await expect(instrument).toHaveCount(0);
  await page.getByRole('button', { name: 'Inspect okx:SPOT:X-Y' }).click();
  await expect(detail.getByText('Spot simulation')).toBeVisible();
  await detail.getByRole('link', { name: '1 min bars' }).click();
  await expect(page.getByRole('heading', { name: 'okx:SPOT:X-Y' })).toBeVisible();
  const start = page.getByRole('group', { name: 'Start · inclusive' });
  const end = page.getByRole('group', { name: 'End · exclusive' });
  await setUTC(start, '2026-01-01T00:00');
  await setUTC(end, '2026-01-01T00:20');
  await page.getByRole('button', { name: 'Read local data' }).click();
  await expect(page.getByText('Unverified intervals: 1')).toBeVisible();
  await expect(page.getByText('No local events in this range.')).toBeVisible();
  await page.getByRole('button', { name: 'Fetch missing data' }).click();
  await page.getByRole('button', { name: 'Start download' }).click();
  await expect(page.getByText('Saved: 20')).toBeVisible({ timeout: 10000 });
  await page.getByRole('button', { name: 'Read again' }).click();
  await expect(page.getByText('The archive reports no gaps for this range.')).toBeVisible();
  await expect(page.getByText('20 of 20 observations')).toBeVisible();
  const data = page.waitForEvent('download');
  await page.getByRole('button', { name: 'Export replay · NDJSON' }).click();
  const stream = await (await data).createReadStream();
  const chunks: Buffer[] = [];
  for await (const part of stream) chunks.push(part);
  const lines = Buffer.concat(chunks)
    .toString('utf8')
    .trimEnd()
    .split('\n')
    .map((l) => JSON.parse(l));
  expect(lines.length).toBe(22);
  expect(lines[0].window.key).toBe('okx:SPOT:X-Y');
  expect(lines[1].point.time).toBe(Date.UTC(2026, 0, 1));
  expect(lines[1].availableAt - lines[1].point.time).toBe(60000);
  expect(lines[1].point.origin).toBe('fixture');
  expect(lines.at(-1)).toEqual({ complete: true });
  await page.getByRole('link', { name: 'Backtest this range' }).click();
  const script = page.getByRole('combobox', { name: 'Pinned strategy revision' });
  await expect(script.getByRole('option', { name: /samples .*Latest/ })).toHaveCount(1);
  const selected = await script
    .getByRole('option', { name: /samples .*Latest/ })
    .getAttribute('value');
  await script.selectOption(selected!);
  await page.getByRole('textbox', { name: 'Lookback window' }).fill('2');
  await page.getByRole('textbox', { name: 'Starting inventory · X' }).fill('1');
  await page.getByRole('textbox', { name: 'Order size' }).fill('0.2');
  await page.getByRole('textbox', { name: 'Cooldown' }).fill('0s');
  const participation = page.getByRole('textbox', { name: 'Volume participation' });
  await participation.fill('0');
  const review = page.getByRole('button', { name: 'Review simulation' });
  await review.click();
  await expect(participation).toHaveAttribute('aria-invalid', 'true');
  await participation.fill('20');
  await review.click();
  await page.getByRole('button', { name: 'Run backtest' }).click();
  await expect(page.getByText('complete', { exact: true })).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  const jump = page.getByRole('button', { name: 'Inspect chart', exact: true });
  await expect(jump).toBeInViewport({ ratio: 1 });
  await jump.press('Enter');
  await expect(page.getByRole('slider', { name: 'Inspect event' })).toBeFocused();
  await expect(page.locator('[data-series="price"]')).toBeInViewport({ ratio: 1 });
  await page.setViewportSize({ width: 1280, height: 900 });
  const r = await readReport(page);
  expect(r.header.observations).toBe(20);
  expect(r.header.key).toBe('okx:SPOT:X-Y');
  expect(r.request.window).toEqual(lines[0].window);
  expect(r.request.selector).toBe(selected);
  expect(r.result.fills.length).toBeGreaterThan(0);
  const fill = r.result.fills[0];
  const point = r.result.curve.find((p) => p.time === fill.time && p.sequence === fill.sequence)!;
  await page.getByRole('button', { name: 'Next fill' }).click();
  const group = page.getByRole('group', { name: 'Fills at event' });
  await expect(group).toBeInViewport();
  await expect(group).toContainText(fill.id);
  await expect(group).toContainText(fill.quantity + ' X @ ' + fill.price + ' Y');
  await expect(group).toContainText(fill.fee + ' ' + fill.feeAsset);
  const inspect = page.getByRole('slider', { name: 'Inspect event' });
  await expect(inspect).toHaveAttribute('aria-valuetext', new RegExp(point.sequence));
  await expect(inspect).toHaveAttribute('aria-valuetext', new RegExp(fill.id));
  await expect(page.locator('[data-value=equity]')).toHaveText(
    point.equity.replace(/^(\d+)(\d{3})(?=\.|$)/, '$1,$2'),
  );
  await expect(page.locator('[data-value=pnl]')).toHaveText(point.pnl);
  await expect(page.locator('[data-value=drawdownPct]')).toHaveText(point.drawdownPct);
  const axisToggle = page.getByText('Axis bounds', { exact: true });
  const axes = page.getByRole('table', { name: 'Exact axis bounds' });
  await axisToggle.press('Enter');
  await expect(axes.getByRole('row', { name: /Drawdown/ })).toContainText(r.result.maxDrawdownPct);
  await axisToggle.press('Space');
  await expect(axes).toBeHidden();
  await expect(inspect).toHaveAttribute('aria-valuetext', new RegExp(fill.id));
  // A readout can be selected and copied. Its horizontal position is
  // not a time coordinate and must not move the inspected fill.
  const reading = page.locator('[data-value=equity]');
  const selectedEvent = await inspect.getAttribute('aria-valuetext');
  await reading.hover();
  await expect(inspect).toHaveAttribute('aria-valuetext', selectedEvent!);
  await reading.dblclick();
  await expect(inspect).toHaveAttribute('aria-valuetext', selectedEvent!);
  await expect(group).toContainText(fill.id);
  await page.getByRole('button', { name: 'Zoom in' }).click();
  await expect(page.getByText('10 of 20 observations')).toBeVisible();
  await page.getByText('Visible series', { exact: true }).click();
  await page.getByRole('checkbox', { name: 'Volume', exact: true }).uncheck();
  await page.getByText('Visible series', { exact: true }).click();
  const viewportState = await inspect.getAttribute('aria-valuetext');
  await page.getByRole('tab', { name: 'Account ledger' }).click();
  await expect(page.getByRole('slider', { name: 'Inspect event' })).toHaveCount(0);
  await page.getByRole('tab', { name: 'Timeline' }).click();
  await expect(inspect).toHaveAttribute('aria-valuetext', viewportState!);
  await expect(page.getByText('10 of 20 observations')).toBeVisible();
  await expect(page.locator('[data-value=volume]')).toHaveCount(0);
  await page.getByRole('tab', { name: /Orders ·/ }).click();
  await page.getByRole('button', { name: 'Inspect chart', exact: true }).press('Enter');
  await expect(inspect).toHaveAttribute('aria-valuetext', viewportState!);
  await expect(inspect).toBeFocused();
  await expect(group).toBeInViewport();
  await page.getByText('Visible series', { exact: true }).click();
  await page.getByRole('checkbox', { name: 'Volume', exact: true }).check();
  await page.getByText('Visible series', { exact: true }).click();
  await page.getByRole('button', { name: 'Reset view' }).click();
  await inspect.press('Home');
  await expect(page.locator('[data-value=price]')).toHaveText(lines[1].point.price);
  const surface = page.locator('[data-series=price] svg');
  const width = await surface.evaluate((svg) => svg.getBoundingClientRect().width);
  await surface.hover({ position: { x: width - 2, y: 15 } });
  await expect(inspect).toHaveAttribute('aria-valuetext', new RegExp(lines[20].point.sequence));
  await surface.click({ position: { x: 2, y: 15 } });
  await expect(inspect).toHaveAttribute('aria-valuetext', new RegExp(lines[1].point.sequence));
  // Start a real captured drag, then model the browser cancelling it
  // (for example to take over touch scrolling).
  const cancel = await page.evaluateHandle(() => {
    let capture: PointerEvent | undefined;
    document.addEventListener(
      'gotpointercapture',
      (event) => {
        capture = event;
      },
      { once: true },
    );
    return () => {
      if (!capture?.target) throw Error('A drag did not acquire the pointer');
      capture.target.dispatchEvent(
        new PointerEvent('pointercancel', { bubbles: true, pointerId: capture.pointerId }),
      );
    };
  });
  const startBox = (await surface.boundingBox())!;
  await page.mouse.down();
  try {
    await page.mouse.move(startBox.x + width * 0.5, startBox.y + 15, { steps: 5 });
    await expect(inspect).not.toHaveAttribute(
      'aria-valuetext',
      new RegExp(lines[1].point.sequence),
    );
    await cancel.evaluate((release) => release());
  } finally {
    await page.mouse.up();
    await cancel.dispose();
  }
  await expect(inspect).toHaveAttribute('max', '19');
  await expect(inspect).toHaveAttribute('aria-valuetext', new RegExp(lines[1].point.sequence));
  // A native text drag must neither zoom the chart nor swallow the
  // next primary press on a data track.
  await reading.dblclick();
  expect(await page.evaluate(() => window.getSelection()?.toString().length)).toBeGreaterThan(0);
  const textBox = (await reading.boundingBox())!;
  await page.mouse.move(textBox.x + 2, textBox.y + 2);
  await page.mouse.down();
  await page.mouse.move(textBox.x + textBox.width - 2, textBox.y + textBox.height + 28, {
    steps: 6,
  });
  await page.mouse.up();
  await expect(inspect).toHaveAttribute('max', '19');
  await expect(inspect).toHaveAttribute('aria-valuetext', new RegExp(lines[1].point.sequence));
  await surface.scrollIntoViewIfNeeded();
  const box = (await surface.boundingBox())!;
  await page.mouse.move(box.x + width * 0.2, box.y + 30);
  await page.mouse.down();
  await page.mouse.move(box.x + width * 0.6, box.y + 50, { steps: 6 });
  await page.mouse.up();
  await expect(inspect).toHaveAttribute('min', '4');
  await expect(inspect).toHaveAttribute('max', '11');
  await page.getByRole('button', { name: 'Reset view' }).click();
  await page.getByText('Chart range', { exact: true }).click();
  const bounds = page.getByRole('group', { name: 'Time range · UTC' });
  const firstTime = bounds.getByRole('group', { name: 'Start · inclusive' });
  const endTime = bounds.getByRole('group', { name: 'End · exclusive' });
  const apply = page.getByRole('button', { name: 'Apply range' });
  await setUTC(firstTime, '2026-01-01T00:01');
  await setUTC(endTime, '2026-01-01T00:01');
  await apply.click();
  await expect(endTime.getByLabel('Time')).toHaveAttribute('aria-invalid', 'true');
  await expect(endTime.getByLabel('Time')).toBeFocused();
  await setUTC(firstTime, '2025-12-31T23:00');
  await setUTC(endTime, '2026-01-01T00:00');
  await apply.click();
  await expect(page.getByText('No loaded events in this interval.')).toBeVisible();
  await setUTC(firstTime, '2026-01-01T00:01');
  await setUTC(endTime, '2026-01-01T00:03');
  await apply.click();
  await expect(page.getByText('2 of 20 observations')).toBeVisible();
  await expect(inspect).toBeFocused();
  await expect(inspect).toHaveAttribute('max', '1');
  await inspect.press('End');
  await expect(inspect).toHaveAttribute('aria-valuetext', new RegExp(lines[2].point.sequence));
  await page.getByRole('button', { name: 'Reset view' }).click();
  await page.getByText('Chart range', { exact: true }).click();
  await setUTC(firstTime, '2026-01-01T00:01');
  await setUTC(endTime, '2026-01-01T00:01:00.001');
  await apply.click();
  const values = page.getByRole('definition');
  await expect(page.getByText('1 of 20 observations')).toBeVisible();
  await expect(values.filter({ hasText: lines[1].point.price }).first()).toBeVisible();
  await expect(
    page.getByText('One event in this view. Expand the range to compare values.'),
  ).toBeVisible();
  await page.getByRole('button', { name: 'Reset view' }).click();
  await page.getByRole('tab', { name: /Fills ·/ }).click();
  const picked = r.result.fills.at(-1)!;
  await page.getByRole('searchbox', { name: 'Order, fill ID or sequence' }).fill(picked.id);
  await page.getByRole('button', { name: 'Show ' + picked.id + ' on chart' }).click();
  await expect(group).toContainText(picked.id);
  await expect(inspect).toHaveAttribute('aria-valuetext', new RegExp(picked.sequence));
  await expect(inspect).toBeFocused();
  await page.getByRole('tab', { name: /Fills ·/ }).click();
  await expect(page.getByRole('searchbox', { name: 'Order, fill ID or sequence' })).toHaveValue(
    picked.id,
  );
  await page.getByRole('tab', { name: 'Timeline' }).click();
  await page.getByRole('button', { name: 'Repeat backtest' }).click();
  await page.getByRole('button', { name: 'Run backtest' }).click();
  await expect(page).not.toHaveURL(new RegExp(r.header.id));
  await expect(page.getByText('complete', { exact: true })).toBeVisible();
  const replay = await readReport(page);
  expect(replay.header.id).not.toEqual(r.header.id);
  expect(replay.inputHash).toBe(r.inputHash);
  expect(replay.result).toEqual(r.result);
  // A catalog update or a correction to local capabilities may make
  // a previous simulation unavailable. Neither invalidates the report.
  let observedAt = replay.instrument.observedAt;
  await page.route(
    (url) =>
      url.pathname === '/markets/instrument' && url.searchParams.get('key') === replay.header.key,
    (route) =>
      route.fulfill({
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: { ...replay.instrument, model: 'quotes', observedAt },
      }),
  );
  let restarts = 0;
  page.on('request', (req) => {
    if (req.method() === 'POST' && new URL(req.url()).pathname === '/simulations/backtest')
      restarts++;
  });
  for (const updated of [false, true]) {
    if (updated) observedAt += 1;
    await page.getByRole('button', { name: 'Repeat backtest' }).click();
    const next = page.getByRole('dialog', { name: 'Repeat backtest' });
    await expect(
      next.getByText('This product has no local execution model.', { exact: false }),
    ).toBeVisible();
    await expect(next.getByRole('button', { name: 'Run backtest' })).toBeDisabled();
    await expect(next).toContainText(
      updated ? 'The listing was refreshed' : 'Local simulation support has changed',
    );
    await next.getByText('Current terms').click();
    await expect(next).toContainText('"model": "quotes"');
    await next.getByRole('button', { name: 'Cancel' }).click();
    await expect(page).toHaveURL(new RegExp(replay.header.id));
  }
  expect(restarts).toBe(0);
  await page.getByRole('button', { name: '简体中文' }).click();
  await page.reload();
  await expect(page.getByRole('heading', { name: '历史回测', exact: true })).toBeVisible();
  await page.getByRole('tab', { name: /成交 ·/ }).click();
  await expect(page.getByText(fill.id, { exact: true })).toBeVisible();
  await page.getByRole('button', { name: '在图表中查看 ' + fill.id }).click();
  await expect(page.getByRole('slider', { name: '查看事件' })).toHaveAttribute(
    'aria-valuetext',
    new RegExp(fill.id),
  );
  await page.getByText('纵轴刻度', { exact: true }).click();
  const scales = page.getByRole('table', { name: '纵轴精确刻度' });
  await expect(scales.getByRole('row', { name: /回撤/ })).toContainText(
    replay.result.maxDrawdownPct,
  );
  await page.getByText('纵轴刻度', { exact: true }).click();
  await expect(scales).toBeHidden();
  await page.getByRole('tab', { name: '账户流水' }).click();
  await expect(page.getByText('初始权益', { exact: false })).toBeVisible();
});

test('TC_017 - reject an incomplete compressed report, then read the same run in place', async ({
  page,
}) => {
  const { id } = localReport.header;
  const path = '/simulations/' + id;
  const bytes = gzipSync(JSON.stringify(localReport));
  const accept: string[] = [];
  const writes: string[] = [];
  let truncated = true;
  page.on('request', (r) => {
    if (!['GET', 'HEAD', 'OPTIONS'].includes(r.method()))
      writes.push(r.method() + ' ' + new URL(r.url()).pathname);
  });
  await page.route(
    (url) => url.pathname === path,
    async (route) => {
      accept.push(route.request().headers().accept);
      await route.fulfill({
        contentType: 'application/gzip',
        headers: {
          'Access-Control-Allow-Origin': new URL(BASE_URL).origin,
          Vary: 'Accept, Accept-Encoding',
        },
        body: truncated ? bytes.subarray(0, -1) : bytes,
      });
    },
  );
  await page.goto(BASE_URL + '/lab?run=' + id);
  const error = page
    .getByRole('alert')
    .filter({ hasText: 'Unable to read the compressed response.' });
  await expect(error).toBeVisible({ timeout: 10000 });
  await expect(page.getByRole('slider')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Export snapshot' })).toHaveCount(0);
  await page.getByRole('button', { name: '简体中文' }).click();
  const message = page.getByRole('alert').filter({ hasText: '无法读取压缩响应，请重新加载。' });
  await expect(message).toBeVisible();
  truncated = false;
  await message.getByRole('button', { name: '重试' }).press('Enter');
  await expect(page.getByRole('heading', { name: '历史回测', exact: true })).toBeVisible();
  await expect(page.getByRole('slider', { name: '查看事件' })).toHaveAttribute('max', '1');
  await expect(page.getByRole('button', { name: '导出快照' })).toBeVisible();
  await expect(page.getByText(id, { exact: true })).toBeVisible();
  expect(accept.length).toBeGreaterThanOrEqual(2);
  expect([...new Set(accept)]).toEqual(['application/gzip, application/json']);
  expect(writes).toEqual([]);
});
