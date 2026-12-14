import { test, expect, BASE_URL } from './test-helpers';

test('TC_005 - Provider modal can be cancelled without changes', async ({ page }) => {
  await page.goto(BASE_URL);
  await page.getByRole('link', { name: 'Connections', exact: true }).click();
  await expect(page).toHaveURL(`${BASE_URL}/connections`);

  const modal = page.getByRole('dialog', { name: 'Add provider' });
  await page.getByRole('button', { name: 'Add provider' }).click();
  await expect(modal).toBeVisible();

  await modal.getByRole('button', { name: 'Cancel' }).click();
  await expect(modal).toBeHidden();
});
