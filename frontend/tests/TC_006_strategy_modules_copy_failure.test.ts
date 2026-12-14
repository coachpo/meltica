import { test, expect, BASE_URL } from './test-helpers';

test('TC_006 - Copying strategy source reports clipboard failure inside the active dialog', async ({
  page,
}) => {
  await page.addInitScript(() =>
    Object.defineProperty(navigator, 'clipboard', {
      value: {
        writeText: async () => {
          throw new DOMException('Denied', 'NotAllowedError');
        },
      },
    }),
  );
  await page.goto(BASE_URL);
  await page.getByRole('link', { name: 'Strategy library', exact: true }).click();
  await expect(page).toHaveURL(`${BASE_URL}/library`);

  await page
    .getByRole('row', { name: /\bcounter\b/i })
    .getByRole('button', { name: 'View source' })
    .click();

  const modal = page.getByRole('dialog', { name: /Source: counter\.js/i });
  await expect(modal).toBeVisible();

  await modal.getByRole('button', { name: 'Copy source' }).click();
  await expect(modal.getByText('Copy failed', { exact: true })).toBeVisible();
  await expect(modal.getByRole('button', { name: 'Copy source' })).toBeFocused();
  await expect(
    modal.getByRole('status').filter({ hasText: 'Clipboard API unavailable' }),
  ).toBeVisible();

  await modal.getByRole('button', { name: 'Close dialog' }).click();
  await expect(modal).toBeHidden();
});

test('TC_006 - keyboard recovery exposes the full copy target instead of a shortened digest', async ({
  page,
  request,
  gateway,
}) => {
  const response = await request.get(gateway.url + '/strategies/modules/counter');
  const hash = (await response.json()).selectedRevisionHash;
  expect(hash).toMatch(/^sha256:[0-9a-f]{64}$/);
  await page.addInitScript(() =>
    Object.defineProperty(navigator, 'clipboard', { value: undefined }),
  );
  await page.goto(BASE_URL + '/library?module=counter');
  const history = page.getByRole('table', { name: 'Revision history' });
  const copy = history.getByRole('button', { name: /Copy hash/ });
  await expect(history.getByText(hash.slice(7, 19), { exact: true })).toBeVisible();
  await copy.press('Space');
  await expect(history.getByRole('status')).toContainText('Copy failed');
  await expect(copy).toBeFocused();
  await page.keyboard.press('Tab');
  const field = history.getByRole('textbox', { name: 'Value to copy manually' });
  await expect(field).toBeFocused();
  await expect(field).toHaveValue(hash);
  await expect(field).not.toBeEditable();
  await expect
    .poll(() =>
      field.evaluate((el: HTMLTextAreaElement) =>
        el.value.slice(el.selectionStart, el.selectionEnd),
      ),
    )
    .toBe(hash);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole('button', { name: '简体中文' }).click();
  await expect(page.getByRole('textbox', { name: '手动复制的完整值' })).toHaveValue(hash);
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth - innerWidth),
  ).toBeLessThanOrEqual(0);
});
