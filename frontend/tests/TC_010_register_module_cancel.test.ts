import { test, expect, BASE_URL, discard } from './test-helpers';

test('TC_010 - Cancelling register module restores modules table', async ({ page }) => {
  await page.goto(BASE_URL);
  await page.getByRole('link', { name: 'Strategy library', exact: true }).click();
  await expect(page).toHaveURL(`${BASE_URL}/library`);

  await page.getByRole('button', { name: 'Register module' }).click();
  const modal = page.getByRole('dialog', { name: 'Register strategy module' });
  await expect(modal).toBeVisible();

  await modal.getByRole('button', { name: 'Insert template' }).click();
  await modal.getByRole('button', { name: 'Cancel' }).click();
  await discard(page);

  await expect(modal).toBeHidden();
  await expect(page.getByRole('table', { name: 'Strategy modules', exact: true })).toBeVisible();
});
