import { test, expect, BASE_URL } from './test-helpers';

test('TC_007 - Strategy module source viewer can be closed cleanly', async ({ page }) => {
  await page.goto(BASE_URL);
  await page.getByRole('link', { name: 'Strategy library', exact: true }).click();
  await expect(page).toHaveURL(`${BASE_URL}/library`);

  await page
    .getByRole('row', { name: /\bcounter\b/i })
    .getByRole('button', { name: 'View source' })
    .click();

  const modal = page.getByRole('dialog', { name: /Source: counter\.js/i });
  await expect(modal).toBeVisible();

  await modal.getByRole('button', { name: 'Close dialog' }).click();
  await expect(modal).toBeHidden();
});

test('TC_007 - only a complete download for the selected digest can be copied or edited', async ({
  page,
  gateway,
}) => {
  const reads: string[] = [];
  const writes: string[] = [];
  page.on('request', (req) => {
    if (['PUT', 'POST', 'DELETE'].includes(req.method())) writes.push(req.method());
  });
  await page.route(
    (url) => url.pathname.endsWith('/source'),
    async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      const path = new URL(route.request().url()).pathname;
      reads.push(path);
      if (reads.length === 1) {
        const part = await route.fetch({
          url: gateway.url + path,
          headers: { ...route.request().headers(), range: 'bytes=0-20' },
          maxRedirects: 0,
        });
        expect(part.status()).toBe(206);
        return route.fulfill({ response: part });
      }
      if (reads.length === 2) {
        const other = await route.fetch({
          url: gateway.url + '/strategies/modules/observer/source',
          maxRedirects: 0,
        });
        expect(other.status()).toBe(200);
        return route.fulfill({ response: other });
      }
      return route.fallback();
    },
  );
  await page.goto(BASE_URL + '/library');
  await page
    .getByRole('row', { name: /\bcounter\b/i })
    .getByRole('button', { name: 'View source' })
    .click();
  const dialog = page.getByRole('dialog', { name: 'Source: counter.js' });
  const copy = dialog.getByRole('button', { name: 'Copy source' });
  const edit = dialog.getByRole('button', { name: 'Edit source' });
  for (const reason of [
    'Unexpected gateway status',
    'The script does not match the reviewed SHA-256.',
  ]) {
    await expect(dialog.getByRole('alert')).toContainText(reason);
    await expect(copy).toHaveCount(0);
    await expect(edit).toHaveCount(0);
    await dialog.getByRole('button', { name: 'Retry request' }).click();
  }
  await expect(copy).toBeVisible();
  await expect(edit).toBeEnabled();
  await expect(dialog.getByRole('alert')).toHaveCount(0);
  expect(reads).toEqual([reads[0], reads[0], reads[0]]);
  expect(decodeURIComponent(reads[0])).toMatch(/\/counter@sha256:[a-f0-9]{64}\/source$/);
  expect(writes).toEqual([]);
});
