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
