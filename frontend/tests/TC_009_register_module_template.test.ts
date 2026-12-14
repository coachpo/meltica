import { test, expect, BASE_URL, discard } from './test-helpers';

test('TC_009 - Register module template inserts metadata skeleton', async ({ page }) => {
  await page.goto(BASE_URL);
  await page.getByRole('link', { name: 'Strategy library', exact: true }).click();
  await expect(page).toHaveURL(`${BASE_URL}/library`);

  await page.getByRole('button', { name: 'Register module' }).click();
  const modal = page.getByRole('dialog', { name: 'Register strategy module' });
  await expect(modal).toBeVisible();

  await modal.getByRole('button', { name: 'Insert template' }).click();
  await modal.getByRole('button', { name: 'Use plain text' }).click();
  const source = modal.getByRole('textbox', { name: 'Strategy JavaScript source' });
  await expect(source).toHaveValue(/module\.exports = \{/);
  await expect(source).toHaveValue(/metadata:/);

  await modal.getByRole('button', { name: 'Close dialog' }).click();
  await discard(page);
  await expect(modal).toBeHidden();
});
