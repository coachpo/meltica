import { test, expect, BASE_URL, discard, grant } from './test-helpers';

test('TC_013 - Risk limits require max position size before saving', async ({ page }) => {
  await page.goto(BASE_URL);
  await page.getByRole('link', { name: 'Risk limits', exact: true }).click();
  await expect(page).toHaveURL(`${BASE_URL}/risk`);

  const editButton = page.getByRole('button', { name: 'Edit limits' });
  await editButton.click();

  const positionSizeInput = page.getByRole('textbox', { name: 'Max position size' });
  await positionSizeInput.fill('');
  await page.getByRole('button', { name: 'Review changes' }).click();

  await expect(positionSizeInput).toHaveAttribute('aria-invalid', 'true');
  await expect(positionSizeInput).toHaveAccessibleDescription(/This value is required/);
  await expect(positionSizeInput).toBeFocused();
  await expect(page.getByText('Cannot apply these limits')).toBeVisible();

  await page.getByRole('button', { name: 'Cancel' }).click();
  await discard(page);
  await expect(editButton).toBeVisible();
});

test('TC_013 - lossy counts and price bands never reach the review as zeros', async ({
  page,
  gateway,
  request,
}) => {
  const url = gateway.url + '/risk/limits';
  const before = await (await request.get(url)).json();
  await page.goto(BASE_URL + '/risk');
  await page.getByRole('button', { name: 'Edit limits' }).click();
  const form = page.getByRole('dialog', { name: 'Edit risk limits' });
  const price = form.getByRole('textbox', { name: 'Price band (%)', exact: true });
  const count = form.getByRole('textbox', { name: 'Kill threshold', exact: true });
  const review = page.getByRole('dialog', { name: 'Review risk changes' });
  await price.fill('1e-400');
  await count.fill('1.00000000000000001');
  await form.getByRole('button', { name: 'Review changes' }).click();
  await expect(price).toHaveAttribute('aria-invalid', 'true');
  await expect(count).toHaveAccessibleDescription(/precision/);
  await expect(review).toHaveCount(0);
  await price.fill('1e-19');
  await count.fill('0');
  await form.getByRole('button', { name: 'Review changes' }).click();
  await expect(review.getByText('0.0000000000000000001', { exact: true })).toBeVisible();
  await expect(review.getByText('0 (off)', { exact: true })).toBeVisible();
  expect((await (await request.get(url)).json()).limits).toEqual(before.limits);
});

test('TC_013 - a small positive risk band survives save, export and review without looking disabled', async ({
  page,
  gateway,
  request,
}) => {
  const address = gateway.url + '/risk/limits';
  await page.goto(BASE_URL + '/risk');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Edit limits' }).click();
  const edit = page.getByRole('dialog', { name: 'Edit risk limits' });
  await edit.getByRole('textbox', { name: 'Price band (%)', exact: true }).fill('1.23e-19');
  await edit
    .getByRole('textbox', { name: 'Concurrent orders', exact: true })
    .fill('9007199254740991');
  await edit.getByRole('button', { name: 'Review changes' }).click();
  const review = page.getByRole('dialog', { name: 'Review risk changes' });
  await expect(review.getByText('0.000000000000000000123', { exact: true })).toBeVisible();
  await expect(review.getByText('9,007,199,254,740,991', { exact: true })).toBeVisible();
  await review.getByRole('button', { name: 'Apply limits' }).click();
  await expect(edit).toBeHidden();
  const current = await (await request.get(address)).json();
  expect(current.limits.priceBandPercent).toBe(1.23e-19);
  expect(current.limits.maxConcurrentOrders).toBe(Number.MAX_SAFE_INTEGER);
  await expect(page.getByText('0.000000000000000000123', { exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'Backup & restore', exact: true }).click();
  const download = page.waitForEvent('download');
  await page.getByRole('button', { name: 'Download JSON' }).click();
  const stream = await (await download).createReadStream();
  const parts: Buffer[] = [];
  for await (const chunk of stream) parts.push(Buffer.from(chunk));
  const saved = Buffer.concat(parts);
  expect(JSON.parse(saved.toString()).risk).toEqual(current.limits);
  await page
    .getByLabel('Import JSON file')
    .setInputFiles({ name: 'risk.json', mimeType: 'application/json', buffer: saved });
  await expect(page.getByText('Loaded risk.json', { exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Validate backup' }).click();
  await expect(page.getByRole('dialog', { name: 'Review context replacement' })).toBeVisible();
});

test('TC_013 - submitting a focused field keeps its label and entire error above the dialog footer', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(BASE_URL + '/risk');
  await page.getByRole('button', { name: 'Edit limits' }).click();
  const form = page.getByRole('dialog', { name: 'Edit risk limits' });
  const band = form.getByRole('textbox', { name: 'Price band (%)', exact: true });
  await band.fill('1e-400');
  await band.evaluate((n) => n.scrollIntoView({ block: 'end' }));
  await band.press('Enter');
  await expect(band).toHaveAttribute('aria-invalid', 'true');
  await expect(band).toBeFocused();
  await expect(band).toBeInViewport({ ratio: 1 });
  await expect(form.getByText('Price band (%)', { exact: false })).toBeInViewport({ ratio: 1 });
  await expect(form.getByText(/This number would lose precision/)).toBeInViewport({ ratio: 1 });
});

test('TC_013 - blur validation does not move a pressed review action before the click', async ({
  page,
}) => {
  await page.setViewportSize({ width: 768, height: 430 });
  await page.goto(BASE_URL + '/risk');
  await page.getByRole('button', { name: 'Edit limits' }).click();
  const form = page.getByRole('dialog', { name: 'Edit risk limits' });
  const field = form.getByRole('textbox', { name: 'Kill threshold', exact: true });
  await field.fill('2.5');
  const submit = form.getByRole('button', { name: 'Review changes' });
  await submit.scrollIntoViewIfNeeded();
  const point = await submit.evaluate((button) => {
    const r = button.getBoundingClientRect();
    return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
  });
  await page.mouse.move(point.x, point.y);
  await page.mouse.down();
  try {
    await page.evaluate(
      () =>
        new Promise<void>((resolve) =>
          requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
        ),
    );
    expect(
      await submit.evaluate(
        (button, p) => button.contains(document.elementFromPoint(p.x, p.y)),
        point,
      ),
    ).toBe(true);
  } finally {
    await page.mouse.up();
  }
  await expect(field).toBeFocused();
  await expect(field).toHaveAttribute('aria-invalid', 'true');
  await expect(
    form.getByText('Enter a whole number of 0 or greater.', { exact: true }),
  ).toBeInViewport({ ratio: 1 });
});

test('TC_013 - inserting a validation error cannot move a checkbox out from under the pointer', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const writes: string[] = [];
  page.on('request', (req) => {
    if (req.method() === 'PUT') writes.push(new URL(req.url()).pathname);
  });
  await page.goto(BASE_URL + '/risk');
  await page.getByRole('button', { name: 'Edit limits' }).click();
  const form = page.getByRole('dialog', { name: 'Edit risk limits' });
  const field = form.getByRole('textbox', { name: 'Kill threshold', exact: true });
  const breaker = form.getByRole('checkbox', { name: /Circuit breaker/ });
  const before = await breaker.isChecked();
  await field.fill('1e-400');
  await breaker.evaluate((n) => n.scrollIntoView({ block: 'center' }));
  const center = await breaker.evaluate((n) => {
    const r = n.getBoundingClientRect();
    return { x: r.x + r.width / 2, y: r.y + r.height / 2 };
  });
  await page.mouse.move(center.x, center.y);
  await page.mouse.down();
  try {
    await page.evaluate(
      () =>
        new Promise<void>((resolve) =>
          requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
        ),
    );
    expect(
      await breaker.evaluate((n, p) => document.elementFromPoint(p.x, p.y) === n, center),
    ).toBe(true);
  } finally {
    await page.mouse.up();
  }
  await expect(breaker).toBeChecked({ checked: !before });
  await expect(field).toHaveAttribute('aria-invalid', 'true');
  expect(writes).toEqual([]);
});

test('TC_013 - adding a cap cannot redirect symbol input to the provider on the next frame', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(BASE_URL + '/risk');
  await page.getByRole('button', { name: 'Edit limits' }).click();
  const dialog = page.getByRole('dialog', { name: 'Edit risk limits' });
  const add = dialog.getByRole('button', { name: 'Add a cap' });
  await expect(add).toBeEnabled();
  const writes: string[] = [];
  page.on('request', (req) => {
    if (req.method() === 'PUT') writes.push(req.url());
  });

  // Let the operator move on before the browser delivers the next frame.
  const now = Date.now();
  await page.clock.install({ time: new Date(now - 60_000) });
  await page.clock.pauseAt(new Date(now));
  await add.press('Enter');
  const first = dialog.getByRole('group', { name: 'Cap 1', exact: true });
  const provider = first.getByRole('combobox', { name: 'Provider' });
  const symbol = first.getByRole('combobox', { name: 'Symbol' });
  await provider.fill('fixture-books');
  await symbol.focus();
  await expect(symbol).toBeFocused();
  await page.clock.runFor(32);
  await page.keyboard.insertText('BTC-USDT');
  await expect(provider).toHaveValue('fixture-books');
  await expect(symbol).toHaveValue('BTC-USDT');
  await expect(symbol).toBeFocused();

  await add.press('Enter');
  const next = dialog.getByRole('group', { name: 'Cap 2', exact: true });
  const newProvider = next.getByRole('combobox', { name: 'Provider' });
  await expect(newProvider).toBeFocused();
  await expect(newProvider).toBeInViewport({ ratio: 1 });
  await expect(symbol).toHaveValue('BTC-USDT');

  // Scrolling to a new row must not scroll the dialog's header off screen.
  await page.setViewportSize({ width: 768, height: 1024 });
  await add.press('Enter');
  const third = dialog.getByRole('group', { name: 'Cap 3', exact: true });
  await expect(third.getByRole('combobox', { name: 'Provider' })).toBeFocused();
  const title = dialog.getByRole('heading', { name: 'Edit risk limits' });
  const review = dialog.getByRole('button', { name: 'Review changes' });
  await expect(title).toBeInViewport({ ratio: 1 });
  await expect(review).toBeInViewport({ ratio: 1 });
  expect(writes).toEqual([]);
});
