import { test, expect, BASE_URL, discard } from './test-helpers';

test('TC_014 - Cancelling risk edits restores original values', async ({ page }) => {
  await page.goto(BASE_URL);
  await page.getByRole('link', { name: 'Risk limits', exact: true }).click();
  await expect(page).toHaveURL(`${BASE_URL}/risk`);

  await page.getByRole('button', { name: 'Edit limits' }).click();
  const positionSizeInput = page.getByRole('textbox', { name: 'Max position size' });
  await positionSizeInput.fill('123');

  await page.getByRole('button', { name: 'Cancel' }).click();
  await discard(page);
  await expect(page.getByRole('button', { name: 'Edit limits' })).toBeVisible();

  await page.getByRole('button', { name: 'Edit limits' }).click();
  await expect(page.getByRole('textbox', { name: 'Max position size' })).toHaveValue('250');
  await page.getByRole('button', { name: 'Cancel' }).click();
});
