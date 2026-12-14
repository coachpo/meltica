import { barrier } from '../scripts/testing/barrier';
import { test, expect, BASE_URL } from './test-helpers';

test('TC_001 - Instances modal toggles JSON spec and Guided form', async ({ page }) => {
  await page.goto(BASE_URL);
  await page.getByRole('link', { name: 'View instances' }).click();
  await expect(page).toHaveURL(`${BASE_URL}/instances`);

  const modal = page.getByRole('dialog', { name: 'Create strategy instance' });
  await page.getByRole('button', { name: 'Create instance', exact: true }).click();
  await expect(modal).toBeVisible();

  await modal.getByRole('tab', { name: 'JSON spec' }).click();
  await expect(modal.getByText('Instance specification')).toBeVisible();

  await modal.getByRole('tab', { name: 'Guided form' }).click();
  await expect(modal.getByLabel('Instance ID')).toBeVisible();

  await modal.getByRole('button', { name: 'Cancel' }).click();
  await expect(modal).toBeHidden();
});

test('TC_001 - a mixed-case JSON module keeps the configured values in guided mode', async ({
  page,
}) => {
  await page.goto(BASE_URL + '/instances');
  await page.getByRole('button', { name: 'Create instance', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Create strategy instance' });
  await dialog.getByRole('tab', { name: 'JSON spec' }).click();
  await dialog.getByRole('button', { name: 'Use plain text' }).click();
  await dialog.getByRole('textbox', { name: 'Instance specification' }).fill(
    JSON.stringify({
      id: 'inspect-only',
      strategy: {
        identifier: ' Samples ',
        selector: 'SAMPLES:latest',
        config: { dry_run: true, lookback_period: 37 },
      },
      scope: { 'fixture-books': { symbols: ['BTC-USDT'] } },
    }),
  );
  await dialog.getByRole('tab', { name: 'Guided form' }).click();
  await expect(dialog.getByRole('combobox', { name: 'Strategy', exact: true })).toHaveValue(
    'samples',
  );
  await expect(dialog.getByRole('combobox', { name: 'Revision policy' })).toHaveValue(
    'samples:latest',
  );
  await expect(dialog.getByRole('textbox', { name: 'Lookback window' })).toHaveValue('37');
  await dialog.getByRole('tab', { name: 'JSON spec' }).click();
  await dialog.getByRole('button', { name: 'Use plain text' }).click();
  const result = JSON.parse(
    await dialog.getByRole('textbox', { name: 'Instance specification' }).inputValue(),
  );
  expect(result.strategy).toMatchObject({
    identifier: 'samples',
    selector: 'samples:latest',
    config: { dry_run: true, lookback_period: 37 },
  });
});

for (const width of [1280, 390]) {
  test(`TC_001 - the guided tab and actions stay put as providers load at ${width}px`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 720 });
    await page.goto(BASE_URL + '/instances?instance=prior-orders');
    const edit = page.getByRole('button', { name: 'Edit settings' });
    await expect(edit).toBeEnabled();
    const providers = barrier();
    await page.route('**/providers', async (route) => {
      await providers.ready;
      await route.fallback();
    });
    const form = page.getByRole('dialog', { name: 'Edit instance' });
    const guided = form.getByRole('tab', { name: 'Guided form' });
    const cancel = form.getByRole('button', { name: 'Cancel' });
    const review = form.getByRole('button', { name: 'Review instance' });
    const loading = form.getByText('Loading providers…', { exact: true });
    const targets = () => Promise.all([cancel.boundingBox(), review.boundingBox()]);
    let waiting;
    try {
      await edit.click();
      await expect(loading).toBeVisible();
      await expect(review).toBeDisabled();
      await guided.hover();
      waiting = await targets();
    } finally {
      providers.release();
    }
    await expect(review).toBeEnabled();
    await expect(loading).toHaveCount(0);
    expect(await targets()).toEqual(waiting);
    // A locator click would move the pointer to the tab's new position.
    await page.mouse.down();
    await page.mouse.up();
    await expect(guided).toHaveAttribute('aria-selected', 'true');
    await expect(form.getByRole('textbox', { name: 'Log prefix' })).toBeVisible();
  });
}
