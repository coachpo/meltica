import { test, expect, BASE_URL } from './test-helpers';

test('TC_002 - Instances require Instance ID when creating', async ({ page }) => {
  await page.goto(BASE_URL);
  await page.getByRole('link', { name: 'View instances' }).click();
  await expect(page).toHaveURL(`${BASE_URL}/instances`);

  const modal = page.getByRole('dialog', { name: 'Create strategy instance' });
  await page.getByRole('button', { name: 'Create instance', exact: true }).click();
  await expect(modal).toBeVisible();

  await modal.getByRole('button', { name: 'Review instance' }).click();
  await expect(modal.getByText('Instance ID is required')).toBeVisible();

  await modal.getByRole('button', { name: 'Cancel' }).click();
  await expect(modal).toBeHidden();
});
