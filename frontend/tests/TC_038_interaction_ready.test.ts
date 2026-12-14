import type { Page, Locator } from '@playwright/test';
import { barrier } from '../scripts/testing/barrier';
import { test, expect, BASE_URL } from './test-helpers';

// Hold the client bundles, not the initial HTML. Navigation links work
// natively, but a control that needs a handler must not accept input yet.
async function preview(page: Page, path: string, controls: Locator[]) {
  const scripts = barrier();
  const chunks = (url: URL) =>
    url.origin === new URL(BASE_URL).origin && url.pathname.endsWith('.js');
  await page.route(chunks, async (route) => {
    await scripts.ready;
    await route.fallback();
  });
  try {
    await page.goto(BASE_URL + path, { waitUntil: 'commit' });
    for (const control of controls) {
      await expect(control).toBeVisible();
      await expect(control).toBeDisabled();
    }
  } finally {
    scripts.release();
  }
  await page.waitForLoadState('load');
  await page.unroute(chunks);
}

test('TC_038 - only accept a search when the catalog can apply it without a document reload', async ({
  page,
}) => {
  const input = page.getByRole('searchbox', { name: 'Exchange instrument ID' });
  const exchange = page.getByRole('combobox', { name: 'Exchange', exact: true });
  const retired = page.getByRole('checkbox', { name: 'Include delisted instruments' });
  const submit = page.getByRole('button', { name: 'Search', exact: true });
  const language = page.getByRole('button', { name: '简体中文' });
  let navigations = 0;
  page.on('request', (req) => {
    if (req.isNavigationRequest()) navigations++;
  });
  await preview(page, '/markets', [input, exchange, retired, submit, language]);
  await expect(input).toBeEnabled();
  await expect(exchange).toBeEnabled();
  await expect(retired).toBeEnabled();
  await expect(language).toBeEnabled();
  await input.fill('not-listed');
  await input.press('Enter');
  await expect(page.getByText('No instruments match these filters.')).toBeVisible();
  await expect(input).toHaveValue('not-listed');
  await input.fill('X-Y');
  await submit.click();
  await expect(page.getByRole('button', { name: 'Inspect okx:SPOT:X-Y' })).toBeVisible();
  expect(navigations).toBe(1);
});

test('TC_038 - backup import and the order stop action are not false entry points before hydration', async ({
  page,
}) => {
  const source = page.getByLabel('Import JSON file');
  const editor = page.getByRole('textbox', { name: 'Backup JSON' });
  const validate = page.getByRole('button', { name: 'Validate backup' });
  await preview(page, '/recovery', [source, editor, validate]);
  await expect(source).toBeEnabled();
  await source.setInputFiles({
    name: 'invalid.json',
    mimeType: 'application/json',
    buffer: Buffer.from('{"providers":'),
  });
  await expect(page.getByRole('main').getByRole('alert')).toContainText('Invalid JSON.');
  const stop = page.getByRole('button', { name: 'Stop new orders', exact: true });
  await preview(page, '/risk', [stop]);
  await expect(stop).toBeEnabled();
  await stop.click();
  await expect(page.getByRole('dialog', { name: 'Stop new spot orders?' })).toBeVisible();
  await page.keyboard.press('Escape');
});

test('TC_038 - a direct instrument link focuses Close while its details are loading', async ({
  page,
}) => {
  const waiting = barrier(),
    started = barrier();
  await page.route(
    (url) => url.pathname === '/markets/instrument',
    async (route) => {
      started.release();
      await waiting.ready;
      await route.fallback();
    },
  );
  const modal = page.getByRole('dialog');
  const close = modal.getByRole('button', { name: 'Close dialog' });
  try {
    await page.goto(BASE_URL + '/markets?instrument=okx%3ASPOT%3AX-Y');
    await started.ready;
    await expect(modal).toContainText('Loading instrument');
    await expect(close).toBeFocused();
  } finally {
    waiting.release();
  }
  await expect(modal.getByRole('button', { name: 'Copy instrument key' })).toBeVisible();
  await expect(close).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(modal).toBeHidden();
  await expect(page.getByRole('main')).toBeFocused();
});
