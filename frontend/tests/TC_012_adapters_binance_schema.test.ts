import { test, expect, BASE_URL } from './test-helpers';

test('TC_012 - Binance adapter schema exposes duration defaults', async ({ page }) => {
  await page.goto(BASE_URL);
  await page.getByRole('link', { name: 'Connections', exact: true }).click();
  await page.getByRole('link', { name: 'Adapter catalog' }).click();
  await expect(page).toHaveURL(`${BASE_URL}/connections/adapters`);

  const card = page
    .locator('section')
    .filter({ has: page.getByRole('heading', { name: 'Binance Spot', exact: true }) });
  await card.getByRole('button', { name: /View settings/ }).click();

  const modal = page.getByRole('dialog', { name: 'Binance Spot' });
  await expect(modal).toBeVisible();
  await expect(modal.getByRole('row', { name: /snapshot_depth/i })).toContainText('1000');
  await expect(modal.getByRole('row', { name: /recv_window/i })).toContainText('5s');

  await modal.getByRole('button', { name: 'Close dialog' }).click();
  await expect(modal).toBeHidden();
});
