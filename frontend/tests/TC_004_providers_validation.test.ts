import { test, expect, BASE_URL } from './test-helpers';

test('TC_004 - Provider creation validates required name', async ({ page }) => {
  await page.goto(BASE_URL);
  await page.getByRole('link', { name: 'Connections', exact: true }).click();
  await expect(page).toHaveURL(`${BASE_URL}/connections`);

  const modal = page.getByRole('dialog', { name: 'Add provider' });
  await page.getByRole('button', { name: 'Add provider' }).click();
  await expect(modal).toBeVisible();

  await modal.getByRole('button', { name: 'Create provider' }).click();
  await expect(modal.getByText('Provider name is required')).toBeVisible();

  await modal.getByRole('button', { name: 'Cancel' }).click();
  await expect(modal).toBeHidden();
});
