import type { Page } from '@playwright/test';
import { barrier } from '../scripts/testing/barrier';
import { test, expect, grant, BASE_URL } from './test-helpers';

async function review(page: Page, token: string) {
  const sends: string[] = [];
  page.on('request', (req) => {
    if (['PUT', 'POST', 'DELETE'].includes(req.method())) sends.push(new URL(req.url()).pathname);
  });
  await page.goto(BASE_URL + '/connections?provider=fixture-account');
  await grant(page, token);
  const edit = page.getByRole('button', { name: 'Edit settings' });
  await edit.focus();
  await page.keyboard.press('Enter');
  const dialog = page.getByRole('dialog', { name: 'Edit provider' });
  const clear = dialog.getByRole('checkbox', {
    name: 'Clear stored credentials before applying these settings',
  });
  await clear.check();
  const opener = dialog.getByRole('button', { name: 'Review changes' });
  await opener.focus();
  await page.keyboard.press('Enter');
  const confirm = page.getByRole('dialog', { name: 'Replace provider settings' });
  await expect(confirm.getByRole('button', { name: 'Cancel' })).toBeFocused();
  return { edit, dialog, clear, opener, confirm, sends };
}

test('TC_034 - repeated Escape cannot discard the connection draft without an explicit decision', async ({
  page,
  gateway,
}) => {
  const { edit, dialog, confirm, clear, sends } = await review(page, gateway.token);
  await expect(confirm.getByRole('button', { name: 'Save provider' })).toBeEnabled();
  const discard = page.getByRole('dialog', { name: 'Unsaved changes' });
  // No intervening activation: the second native cancel may be non-cancelable.
  await page.keyboard.press('Escape');
  await page.keyboard.press('Escape');
  await expect(discard.getByRole('button', { name: 'Keep editing' })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(discard).toBeHidden();
  await expect(dialog).toBeVisible();
  await expect(clear).toBeChecked();
  await page.keyboard.press('Escape');
  await expect(discard.getByRole('button', { name: 'Keep editing' })).toBeFocused();
  await discard.getByRole('button', { name: 'Discard changes' }).click();
  await expect(dialog).toBeHidden();
  await expect(edit).toBeFocused();
  expect(sends).toEqual([]);
});

test('TC_034 - canceling an asynchronous review returns focus to its original trigger', async ({
  page,
  gateway,
}) => {
  const { confirm, clear, opener, sends } = await review(page, gateway.token);
  await expect(confirm.getByRole('button', { name: 'Save provider' })).toBeEnabled();
  await page.keyboard.press('Escape');
  await expect(opener).toBeFocused();
  await expect(clear).toBeChecked();
  await page.keyboard.press('Enter');
  await expect(confirm.getByRole('button', { name: 'Cancel' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(opener).toBeFocused();
  expect(sends).toEqual([]);
});

test('TC_034 - after retrying a failed review, keyboard focus stays in the dialog and away from the destructive action', async ({
  page,
  gateway,
}) => {
  let failed = false;
  await page.route(
    (url) => url.pathname === '/transfers/impact',
    (route) => {
      if (route.request().method() !== 'GET' || failed) return route.fallback();
      failed = true;
      return route.fulfill({
        status: 503,
        headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
        json: { error: 'journal unavailable' },
      });
    },
  );
  const { confirm, sends } = await review(page, gateway.token);
  const retry = confirm.getByRole('button', { name: 'Retry journal check' });
  await retry.focus();
  await page.keyboard.press('Enter');
  const submit = confirm.getByRole('button', { name: 'Save provider' });
  await expect(submit).toBeEnabled();
  await expect(retry).toHaveCount(0);
  await expect.poll(() => confirm.evaluate((el) => el.contains(document.activeElement))).toBe(true);
  await expect(submit).not.toBeFocused();
  await page.keyboard.press('Escape');
  await expect(confirm).toBeHidden();
  expect(sends).toEqual([]);
});

async function draft(page: Page) {
  const sends: string[] = [];
  page.on('request', (req) => {
    if (['PUT', 'POST', 'DELETE'].includes(req.method())) sends.push(new URL(req.url()).pathname);
  });
  await page.goto(BASE_URL + '/instances?instance=prior-orders');
  const edit = page.getByRole('button', { name: 'Edit settings' });
  await edit.click();
  const dialog = page.getByRole('dialog', { name: 'Edit instance' });
  await dialog.getByRole('tab', { name: 'Guided form' }).click();
  const prefix = dialog.getByRole('textbox', { name: 'Log prefix' });
  await prefix.fill('unsubmitted operator draft');
  await page.reload();
  await expect(prefix).toHaveValue('unsubmitted operator draft');
  return { edit, prefix, sends };
}

test('TC_034 - closing a stale instance draft keeps it isolated until explicit discard', async ({
  page,
  gateway,
  request,
}) => {
  const { edit, sends } = await draft(page);
  const { revision } = await (await request.get(gateway.url + '/control/revision')).json();
  const path = gateway.url + '/strategy/instances/prior-orders';
  const start = await request.post(path + '/start', {
    headers: { authorization: 'Bearer ' + gateway.token, 'X-Meltica-Revision': revision },
    maxRedirects: 0,
  });
  expect(start.ok()).toBe(true);
  await page.reload();
  const saved = page.getByRole('dialog');
  const text = 'unsubmitted operator draft';
  await expect(saved).toContainText(text);
  await expect(saved.getByRole('button', { name: 'Review instance' })).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(saved).toBeHidden();
  await edit.click();
  await expect(saved).toContainText(text);
  await expect(saved.getByRole('button', { name: 'Review instance' })).toHaveCount(0);
  await saved.getByRole('button', { name: 'Close dialog' }).click();
  await page.reload();
  await expect(saved).toContainText(text);
  await saved.getByRole('button', { name: 'Discard draft' }).click();
  await expect(saved).toBeHidden();
  await edit.click();
  await expect(saved.getByRole('button', { name: 'Review instance' })).toBeVisible();
  await saved.getByRole('tab', { name: 'Guided form' }).click();
  await expect(saved.getByRole('textbox', { name: 'Log prefix' })).not.toHaveValue(text);
  const current = await (await request.get(path)).json();
  expect(current.running).toBe(true);
  expect(current.strategy.config.logger_prefix).not.toBe(text);
  expect(sends).toEqual([]);
});

test('TC_034 - closing while the current instance is unavailable does not erase the saved draft', async ({
  page,
}) => {
  const { prefix, sends } = await draft(page);
  let available = false;
  await page.route('**/strategy/instances/prior-orders', (route) =>
    available
      ? route.fallback()
      : route.fulfill({
          status: 404,
          headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
          json: { error: 'instance not found' },
        }),
  );
  await page.reload();
  const close = page.getByRole('button', { name: 'Close editor' });
  await expect(page.getByRole('button', { name: 'Review instance' })).toHaveCount(0);
  await close.click();
  await expect(close).toBeHidden();
  available = true;
  await page.reload();
  await expect(prefix).toHaveValue('unsubmitted operator draft');
  expect(sends).toEqual([]);
});

test('TC_034 - authorizing private history from the page returns to a usable reading point', async ({
  page,
  gateway,
}) => {
  await page.goto(BASE_URL + '/orders');
  const main = page.getByRole('main');
  const open = main.getByRole('button', { name: 'Open Access' });
  // focus() does not wait for a server-rendered button to become interactive.
  await expect(open).toBeEnabled();
  await open.focus();
  await expect(open).toBeFocused();
  await page.keyboard.press('Enter');
  await page.getByLabel('Gateway token', { exact: true }).fill(gateway.token);
  await page.getByRole('button', { name: 'Set token', exact: true }).press('Enter');
  await expect(page.getByRole('button', { name: 'Access · token set' })).toBeVisible();
  await expect(open).toHaveCount(0);
  await expect(main).toBeFocused();
});

test('TC_034 - retrying a failed snapshot preview and closing it keep the original action focused', async ({
  page,
}) => {
  await page.goto(BASE_URL + '/recovery');
  await expect(page.getByText('Dynamic instances', { exact: true })).toBeVisible();
  const view = page.getByRole('button', { name: 'View JSON' });
  const held = barrier();
  const release = barrier();
  let reads = 0;
  await page.route('**/context/backup', async (route) => {
    expect(route.request().method()).toBe('GET');
    if (++reads !== 1) return route.fallback();
    held.release();
    await release.ready;
    await route.fulfill({
      status: 400,
      headers: { 'Access-Control-Allow-Origin': new URL(BASE_URL).origin },
      json: { error: 'snapshot unavailable' },
    });
  });
  try {
    await view.press('Enter');
    await held.ready;
    await expect(view).toBeDisabled();
    await expect(view).toBeFocused();
    await expect(page.getByRole('button', { name: 'Download JSON' })).toBeDisabled();
    await expect(page.getByRole('button', { name: 'Copy snapshot' })).toBeDisabled();
    await page.keyboard.press('Enter');
  } finally {
    release.release();
  }
  await expect(page.getByRole('main')).toContainText('snapshot unavailable');
  expect(reads).toBe(1);
  await expect(view).toBeEnabled();
  await expect(view).toBeFocused();
  await page.keyboard.press('Enter');
  const opened = page.getByRole('dialog', { name: 'Context snapshot' });
  await expect(opened).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(opened).toHaveCount(0);
  await expect(view).toBeFocused();
  expect(reads).toBe(2);
});
