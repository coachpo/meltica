import { createHash } from 'node:crypto';
import { expect, test, BASE_URL, grant } from './test-helpers';

test('TC_015 register a module using the plain text source editor', async ({ page }) => {
  await page.goto(BASE_URL + '/library');
  await page.getByRole('button', { name: 'Register module' }).click();
  await expect(page.locator('[data-slot="module-source-editor"]')).toBeVisible();
  await page.getByRole('button', { name: 'Use plain text' }).click();
  await expect(page.getByRole('textbox', { name: 'Strategy JavaScript source' })).toBeEditable();
});

test('TC_015 - reject corrupt source and preview the original UTF-8 bytes including BOM and CRLF', async ({
  page,
  gateway,
  request,
}) => {
  await page.goto(BASE_URL + '/library');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Register module' }).click();
  const editor = page.getByRole('dialog', { name: 'Register strategy module' });
  const file = editor.getByLabel('Load .js or .mjs');
  const review = editor.getByRole('button', { name: 'Review module' });
  await file.setInputFiles({
    name: 'broken.js',
    mimeType: 'text/javascript',
    buffer: Buffer.from([47, 47, 255]),
  });
  await expect(editor).toContainText('Invalid UTF-8');
  await expect(review).toBeDisabled();
  const bytes = Buffer.from(
    '\ufeff// 中文\r\nmodule.exports={metadata:{name:"bytes",tag:"v1",displayName:"Byte check",config:[],events:["Trade"]},create(){return {}}};\r\n',
  );
  await file.setInputFiles({ name: 'original.js', mimeType: 'text/javascript', buffer: bytes });
  await expect(editor.getByText(/Loaded original\.js/)).toBeVisible();
  await review.click();
  const hash = 'sha256:' + createHash('sha256').update(bytes).digest('hex');
  const dialog = page.getByRole('dialog', { name: 'Stage this revision' });
  await expect(dialog.getByText(hash)).toBeVisible();
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  const manifest = await (await request.get(gateway.url + '/strategies/registry')).json();
  expect(manifest.registry).not.toHaveProperty('bytes');
});

test('TC_015 - edit in the enhanced source editor and switch surfaces without losing the draft', async ({
  page,
}) => {
  const errors: Error[] = [];
  page.on('pageerror', (error) => errors.push(error));
  await page.goto(BASE_URL + '/library');
  await page.getByRole('button', { name: 'Register module' }).click();
  const dialog = page.getByRole('dialog', { name: 'Register strategy module' });
  const field = dialog.getByRole('textbox', { name: 'Strategy JavaScript source' });
  await expect(field).toHaveAttribute('contenteditable', 'true');
  await field.focus();
  await page.keyboard.insertText('// 运行检查');
  await dialog.getByRole('button', { name: 'Find in document' }).click();
  const search = dialog.getByRole('textbox', { name: 'Find', exact: true });
  await expect(search).toBeFocused();
  await search.fill('运行');
  await search.press('Control+Enter');
  await expect(page.getByRole('dialog')).toHaveCount(1);
  await expect(dialog.getByRole('button', { name: 'replace all', exact: true })).toBeEnabled();
  await search.press('Escape');
  await expect(field).toBeFocused();
  await dialog.getByRole('button', { name: 'Use plain text' }).click();
  await expect(field).toHaveValue('// 运行检查');
  await field.fill('// 持续编辑');
  await dialog.getByRole('button', { name: 'Use code editor' }).click();
  await expect(field).toHaveAttribute('contenteditable', 'true');
  await expect(field).toContainText('// 持续编辑');
  expect(errors).toEqual([]);
});

test('TC_015 - replace a just-edited document synchronously and preview exactly the next visible draft', async ({
  page,
  gateway,
}) => {
  await page.clock.install({ time: new Date('2026-12-11T00:00:00Z') });
  await page.goto(BASE_URL + '/library');
  await grant(page, gateway.token);
  await page.getByRole('button', { name: 'Register module' }).click();
  const modal = page.getByRole('dialog', { name: 'Register strategy module' });
  const field = modal.getByRole('textbox', { name: 'Strategy JavaScript source' });
  await expect(field).toHaveAttribute('contenteditable', 'true');
  await page.clock.pauseAt(new Date('2026-12-11T00:05:00Z'));
  await field.focus();
  await page.keyboard.insertText('// previous document');
  await page.clock.runFor(30);
  await expect(field).toContainText('previous document');
  await modal.getByRole('button', { name: 'Insert template' }).click();
  await page.getByRole('button', { name: 'Replace source' }).click();
  await expect(page.getByRole('dialog')).toHaveCount(1);
  await page.clock.runFor(30);
  await expect(field).toContainText('module.exports');
  await field.focus();
  await page.keyboard.insertText('/* revised */');
  await page.clock.runFor(400);
  await expect(field).toContainText('/* revised */');
  await expect(field).not.toContainText('previous document');
  await modal.getByRole('button', { name: 'Use plain text' }).click();
  const expected = await field.inputValue();
  expect(expected).toContain('/* revised */');
  expect(expected).toContain('module.exports');
  expect(expected).not.toContain('previous document');
  const posted = page.waitForRequest(
    (req) => req.method() === 'POST' && new URL(req.url()).searchParams.get('preview') === 'true',
  );
  await modal.getByRole('button', { name: 'Review module' }).click();
  expect((await posted).postDataJSON().source).toBe(expected);
  const hash = 'sha256:' + createHash('sha256').update(expected).digest('hex');
  await expect(
    page.getByRole('dialog', { name: 'Stage this revision' }).getByText(hash),
  ).toBeVisible();
});
