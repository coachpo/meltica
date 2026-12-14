import { test, expect, BASE_URL } from './test-helpers';

test('TC_011 - OKX adapter schema lists required fields', async ({ page }) => {
  await page.goto(BASE_URL);
  await page.getByRole('link', { name: 'Connections', exact: true }).click();
  await page.getByRole('link', { name: 'Adapter catalog' }).click();
  await expect(page).toHaveURL(`${BASE_URL}/connections/adapters`);

  const card = page
    .locator('section')
    .filter({ has: page.getByRole('heading', { name: 'OKX Spot', exact: true }) });
  await card.getByRole('button', { name: /View settings/ }).click();

  const modal = page.getByRole('dialog', { name: 'OKX Spot' });
  await expect(modal).toBeVisible();
  await expect(modal.getByRole('row', { name: /api_key\s+string/i })).toBeVisible();
  await expect(modal.getByRole('row', { name: /instrument_refresh_interval/i })).toContainText(
    '15m0s',
  );

  await modal.getByRole('button', { name: 'Close dialog' }).click();
  await expect(modal).toBeHidden();
});
