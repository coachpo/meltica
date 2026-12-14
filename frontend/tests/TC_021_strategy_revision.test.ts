import { test, expect, BASE_URL, grant } from './test-helpers';
import type { Page } from '@playwright/test';
import { createHash } from 'node:crypto';

async function stage(page: Page, source: string, moveLatest = false) {
  const editor = page.getByRole('dialog', { name: /Register strategy module|Edit source/ });
  await editor.getByRole('button', { name: 'Use plain text' }).click();
  await editor.getByRole('textbox', { name: 'Strategy JavaScript source' }).fill(source);
  const move = editor.getByRole('checkbox', { name: 'Move latest if the strategy exists' });
  await expect(move).not.toBeChecked();
  if (moveLatest) await move.check();
  await editor.getByRole('button', { name: 'Review module' }).click();
  const confirm = page.getByRole('dialog', { name: 'Stage this revision' });
  const hash = 'sha256:' + createHash('sha256').update(source).digest('hex');
  await expect(confirm.getByText(hash)).toBeVisible();
  await confirm.getByRole('button', { name: 'Stage revision' }).click();
  await expect(confirm).toBeHidden();
  await expect(page.getByText('Registry changes waiting for refresh')).toBeVisible();
  return hash;
}

async function refresh(page: Page) {
  await page.getByRole('button', { name: 'Review refresh', exact: true }).click();
  const runtime = page.getByRole('dialog', { name: 'Refresh runtime' });
  await runtime.getByRole('button', { name: 'Review refresh' }).click();
  const review = page.getByRole('dialog', { name: 'Confirm runtime refresh' });
  await expect(review.getByText(/\["operator-demo"\]/)).toBeVisible();
  await expect(
    review
      .getByRole('group', { name: 'Catalog changes' })
      .getByText('operator-demo', { exact: true }),
  ).toBeVisible();
  await review.getByRole('button', { name: 'Refresh runtime' }).click();
  await page
    .getByRole('dialog', { name: 'Refresh results' })
    .getByRole('button', { name: 'Done' })
    .click();
  await expect(page.getByText('Registry changes waiting for refresh')).toHaveCount(0);
}

test('TC_021 - stage and reload a registered strategy, edit code, verify usage and retire its aliases', async ({
  page,
  gateway,
  request,
}) => {
  const text =
    'module.exports = {metadata:{name:"operator-demo",tag:"v1",displayName:"Operator Demo",description:"First reviewed revision",config:[],events:["Trade"]},create(){return {onTrade(){}}}};';
  const modules = async () =>
    (await (await request.get(gateway.url + '/strategies/modules')).json()).modules;
  await page.goto(BASE_URL + '/library');
  await grant(page, gateway.token);
  const register = page.getByRole('button', { name: 'Register module' });
  await register.click();
  const original = await stage(page, text);
  await expect(page.getByRole('button', { name: 'Review refresh', exact: true })).toBeFocused();
  const link = page.getByRole('link', { name: 'Operator Demo', exact: true });
  await expect(link).toHaveCount(0);
  expect(JSON.stringify(await modules())).not.toContain(original);
  await refresh(page);
  await expect(link).toBeFocused();
  await link.click();
  await expect(page.getByText('First reviewed revision')).toBeVisible();
  const moduleURL = page.url();
  await page.getByRole('link', { name: 'Backtest revision' }).click();
  await page.getByRole('button', { name: 'Choose an instrument' }).click();
  await page.getByRole('button', { name: 'Inspect okx:SPOT:X-Y' }).click();
  const pin = page.getByRole('combobox', { name: 'Pinned strategy revision' });
  await expect(pin).toHaveValue('operator-demo@' + original);
  // A native reload must not insert an extra history entry.
  const length = await page.evaluate(() => history.length);
  const draftURL = page.url();
  await Promise.all([page.waitForEvent('load'), page.evaluate(() => location.reload())]);
  await expect(page).toHaveURL(draftURL);
  expect(await page.evaluate(() => history.length)).toBe(length);
  await expect(pin).toHaveValue('operator-demo@' + original);
  await expect(page.getByText('First reviewed revision')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Access · no token' })).toBeVisible();
  await grant(page, gateway.token);
  await page.goBack();
  await expect(page).toHaveURL(moduleURL);
  await page.getByRole('button', { name: 'View usage' }).click();
  const usage = page.getByRole('dialog', { name: 'Revision usage' });
  await usage.getByRole('checkbox', { name: 'Include stopped instances' }).check();
  await expect(usage.getByText('No matching instances')).toBeVisible();
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: 'View source' }).click();
  await page.getByRole('button', { name: 'Edit source' }).click();
  const next = await stage(page, text.replace('"v1"', '"v2"').replace('First', 'Second'), true);
  expect(next).not.toEqual(original);
  await refresh(page);
  await link.click();
  await expect(page.getByText('Second reviewed revision')).toBeVisible();
  const tags = page.getByRole('table', { name: 'Revision aliases' });
  await page.getByRole('button', { name: 'Assign tag' }).click();
  const assign = page.getByRole('dialog', { name: 'Assign tag' });
  await assign.getByRole('textbox', { name: 'Tag' }).fill('Review');
  await assign.getByRole('combobox', { name: 'Target revision' }).selectOption(original);
  await assign.getByRole('button', { name: 'Assign tag' }).click();
  const alias = tags.getByRole('row', { name: /Review/ });
  await expect(alias).toContainText(original.slice(7, 19));
  await alias.getByRole('button', { name: 'Move tag', exact: true }).click();
  const move = page.getByRole('dialog', { name: 'Move tag', exact: true });
  await move.getByRole('combobox', { name: 'Target revision' }).selectOption(next);
  await move.getByRole('button', { name: 'Move tag', exact: true }).click();
  await expect(alias).toContainText(next.slice(7, 19));
  await alias.getByRole('button', { name: 'Remove tag' }).click();
  await page
    .getByRole('dialog', { name: 'Remove tag' })
    .getByRole('button', { name: 'Remove tag' })
    .click();
  await expect(alias).toHaveCount(0);
  await page.getByRole('button', { name: 'Delete revision ' + original.slice(7, 19) }).click();
  await page
    .getByRole('dialog', { name: 'Delete revision' })
    .getByRole('button', { name: 'Delete revision' })
    .click();
  await expect(register).toBeVisible();
  await link.click();
  await expect(page.getByRole('table', { name: 'Revision history' }).getByRole('row')).toHaveCount(
    2,
  );
  await page.getByRole('button', { name: 'Delete module' }).click();
  await page
    .getByRole('dialog', { name: 'Delete module' })
    .getByRole('button', { name: 'Delete module' })
    .click();
  await expect(register).toBeVisible();
  await expect(link).toHaveCount(0);
  expect(JSON.stringify(await modules())).not.toContain('operator-demo');
});

test('TC_021 - review a non-latest addition by its actual version, hash and contract without changing the loaded default', async ({
  page,
  gateway,
  request,
}) => {
  const modules = gateway.url + '/strategies/modules';
  const selector = modules + '/observer';
  const before = await (await request.get(selector)).json();
  const src = await (await request.get(selector + '/source')).text();
  const next = src.replace('tag: "fixture-1"', 'tag: "separate-venue"');
  expect(next).not.toBe(src);
  await page.goto(BASE_URL + '/library');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Register module' }).click();
  const digest = await stage(page, next);
  const change = page.getByRole('group', { name: 'Staged changes · observer' });
  await expect(change.getByText('latest unchanged', { exact: true })).toBeVisible();
  await expect(change).toContainText('separate-venue');
  await expect(change).toContainText(digest.slice(7, 19));
  await change.getByRole('button', { name: 'Review refresh' }).click();
  await page
    .getByRole('dialog', { name: 'Refresh runtime' })
    .getByRole('button', { name: 'Review refresh' })
    .click();
  const review = page.getByRole('dialog', { name: 'Confirm runtime refresh' });
  const details = review.getByRole('group', { name: 'Catalog changes' });
  await expect(details.getByText(digest, { exact: true })).toBeVisible();
  await expect(details).toContainText('separate-venue');
  await expect(details).toContainText('Contract 2');
  await expect(details).toContainText('latest unchanged');
  await expect(details.getByText(before.selectedRevisionHash, { exact: true })).toHaveCount(0);
  await expect(
    review.getByRole('group', { name: 'prior-orders' }).getByText('Pin unchanged'),
  ).toBeVisible();
  await review.getByRole('button', { name: 'Refresh runtime', exact: true }).click();
  await page
    .getByRole('dialog', { name: 'Refresh results' })
    .getByRole('button', { name: 'Done' })
    .click();
  await expect(page.getByText('Registry changes waiting for refresh')).toHaveCount(0);
  const after = await (await request.get(selector)).json();
  expect(after.selectedRevisionHash).toBe(before.selectedRevisionHash);
  expect(after.tagAliases['separate-venue']).toBe(digest);
  expect(after.revisions).toContainEqual(
    expect.objectContaining({ hash: digest, contract: 2, tag: 'separate-venue' }),
  );
});

test('TC_021 - a committed removal with incomplete file cleanup is not offered again', async ({
  page,
  gateway,
  request,
}) => {
  const endpoint = '/strategies/modules/samples';
  const target = await (await request.get(gateway.url + endpoint)).json();
  const hash = target.selectedRevisionHash;
  let submissions = 0;
  await page.route('**' + endpoint, async (route) => {
    if (route.request().method() !== 'DELETE') return route.fallback();
    submissions++;
    const response = await route.fetch({ url: gateway.url + endpoint, maxRedirects: 0 });
    expect(response.status()).toBe(204);
    await route.fulfill({
      status: 409,
      json: {
        status: 'error',
        error: 'revision_cleanup_incomplete',
        message:
          'Removed from registry. Verify the listed local files. Do not repeat the deletion.',
        details: { selector: 'samples', remainingHashes: [hash] },
      },
    });
  });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(BASE_URL + '/library?module=samples');
  await grant(page, gateway.token);
  const action = { name: 'Delete module', exact: true };
  await page.getByRole('button', action).click();
  await page.getByRole('dialog', action).getByRole('button', action).click();
  const outcome = page.getByRole('dialog', { name: 'Removed from registry, cleanup incomplete' });
  await expect(outcome).toContainText('samples');
  await expect(outcome).toContainText(hash);
  await expect(outcome.getByRole('button', action)).toHaveCount(0);
  await expect(outcome.getByRole('button', { name: 'Done' })).toBeFocused();
  expect((await request.get(gateway.url + endpoint)).status()).toBe(404);
  await page.keyboard.press('Escape');
  await expect(page).toHaveURL(BASE_URL + '/library');
  await expect(page.getByText('Delete failed')).toHaveCount(0);
  await expect(page.getByRole('link', { name: 'Sample intervals', exact: true })).toHaveCount(0);
  expect(submissions).toBe(1);
});

test('TC_021 - distinguish hard pins from alias followers before removing the loaded default', async ({
  page,
  gateway,
  request,
}) => {
  const modules = gateway.url + '/strategies/modules';
  const read = async () => (await request.get(modules + '/observer')).json();
  const original = (await read()).selectedRevisionHash;
  const source = await (await request.get(modules + '/observer/source')).text();
  const headers = { Authorization: 'Bearer ' + gateway.token };
  const add = async (tag: string, moveLatest: boolean) => {
    const data = { source: source.replace('tag: "fixture-1"', 'tag: "' + tag + '"'), moveLatest };
    const options = { data, headers, maxRedirects: 0 };
    const preview = await request.post(modules + '?preview=true', options);
    expect(preview.status()).toBe(200);
    const { review, module: entry } = await preview.json();
    const staged = await request.post(
      modules + '?' + new URLSearchParams({ review: review.key }),
      options,
    );
    expect(staged.status()).toBe(201);
    return entry.hash as string;
  };
  const replacement = await add('Alternative', false);
  const current = await add('Temporary', true);
  const { registryRevision } = await (
    await request.get(gateway.url + '/strategies/registry')
  ).json();
  const { revision } = await (await request.get(gateway.url + '/control/revision')).json();
  const refreshed = await request.post(gateway.url + '/strategies/refresh', {
    data: { registryRevision, strategies: ['observer:Temporary'] },
    maxRedirects: 0,
    headers: { ...headers, 'X-Meltica-Revision': revision },
  });
  expect(refreshed.status()).toBe(200);
  expect((await read()).selectedRevisionHash).toBe(current);
  const pins = async () =>
    (await (await request.get(gateway.url + '/strategy/instances')).json()).instances.map(
      (row: { strategyHash: string }) => row.strategyHash,
    );
  expect(await pins()).toEqual([original, original]);
  await page.goto(BASE_URL + '/library?module=observer');
  await grant(page, gateway.token);
  let mutations = 0;
  page.on('request', (req) => {
    if (req.method() === 'DELETE') mutations++;
  });
  const open = (hash: string) =>
    page.getByRole('button', { name: 'Delete revision ' + hash.slice(7, 19) }).click();
  const dialog = page.getByRole('dialog', { name: 'Delete revision' });
  const submit = dialog.getByRole('button', { name: 'Delete revision' });
  await open(current);
  await expect(dialog).toContainText('New latest');
  const outgoing = dialog.getByRole('listitem').filter({ hasText: current });
  await expect(outgoing).toBeVisible();
  await expect(outgoing.getByText('Temporary', { exact: true })).toHaveCount(2);
  await expect(outgoing).toContainText('Current aliases');
  await expect(outgoing.getByText('latest', { exact: true })).toBeVisible();
  await expect(dialog.getByText('Alternative', { exact: true })).toBeVisible();
  await expect(dialog).toContainText(current);
  await expect(dialog).toContainText(replacement);
  const future = dialog.getByRole('group', { name: 'On the next matching refresh' });
  for (const name of ['prior-orders', 'wallet-user']) {
    const row = future.getByRole('group', { name });
    await expect(row).toContainText(original);
    await expect(row).toContainText(replacement);
    await expect(row).toContainText('Save the new pin, stay stopped');
  }
  await expect(submit).toBeEnabled();
  await page.keyboard.press('Escape');
  await open(original);
  await expect(dialog).toContainText('Even stopped instances keep their pins.');
  await expect(dialog).toContainText('prior-orders');
  await expect(submit).toBeDisabled();
  await page.keyboard.press('Escape');
  expect(mutations).toBe(0);
  await open(current);
  await submit.click();
  await expect(page).toHaveURL(BASE_URL + '/library');
  expect((await read()).selectedRevisionHash).toBe(replacement);
  expect(await pins()).toEqual([original, original]);
  expect(mutations).toBe(1);
});
