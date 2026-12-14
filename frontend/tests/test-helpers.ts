import { test as base, expect, type Page } from '@playwright/test';
import { execFile, spawn } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import {
  fixtureLimits,
  withConsoleGateway,
  withConsoleTemplate,
} from '../scripts/testing/console-gateway';
import { mkdir, mkdtemp, unlink, rmdir } from 'node:fs/promises';
import { devNull } from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';

export const BASE_URL = process.env.PLAYWRIGHT_BASE_URL ?? 'http://127.0.0.1:3000';
const gatewayOrigin = 'http://127.0.0.1:8880';
const consoleOrigin = new URL(BASE_URL).origin;
if (!['http://127.0.0.1:3000', 'http://localhost:3000'].includes(consoleOrigin))
  throw Error('Use a local Meltica preview on port 3000.');

interface Gateway {
  url: string;
  token: string;
  sourceUrl: string;
}

type StartGateway = (
  token: string,
  flags: string[],
  run: (address: Omit<Gateway, 'token'>) => Promise<void>,
) => Promise<void>;

// Only the compiler output and migrated template belong to the worker.
// Every case owns its process, database, access token and registry.
// No mutation, signed read or access token reaches a developer's gateway.
export const test = base.extend<
  { gateway: Gateway; loseRestoreReceipt: boolean; loseStartReceipt: boolean },
  { fixtureBinary: string; startGateway: StartGateway }
>({
  loseRestoreReceipt: [false, { option: true }],
  loseStartReceipt: [false, { option: true }],
  fixtureBinary: [
    async ({ browserName }, provide, worker) => {
      const backend = path.resolve('..', 'backend');
      await mkdir(worker.project.outputDir, { recursive: true });
      const dir = await mkdtemp(path.join(worker.project.outputDir, browserName + '-gateway-'));
      const binary = path.join(
        dir,
        process.platform === 'win32' ? 'console.test.exe' : 'console.test',
      );
      try {
        await promisify(execFile)(
          'go',
          ['test', '-c', '-race', '-o', binary, './tests/contract/console'],
          { cwd: backend, timeout: 110_000 },
        );
        await provide(binary);
      } finally {
        await unlink(binary).catch((e: NodeJS.ErrnoException) => {
          if (e.code !== 'ENOENT') throw e;
        });
        await rmdir(dir);
      }
    },
    { scope: 'worker', timeout: 120_000 },
  ],
  startGateway: [
    async ({ fixtureBinary: binary }, provide) => {
      const cwd = path.resolve('..', 'backend', 'tests/contract/console');
      // pgx also consults service and password files when given an endpoint.
      const env: NodeJS.ProcessEnv = {
        ...process.env,
        PGPASSFILE: devNull,
        MELTICA_CONSOLE_DATABASE_KEY: randomUUID(),
      };
      delete env.PGSERVICE;
      delete env.PGSERVICEFILE;
      const deadline = performance.now() + fixtureLimits.startupMs;
      const owner = spawn(binary, ['-console-template'], {
        cwd,
        env,
        stdio: ['pipe', 'pipe', 'inherit'],
      });
      await withConsoleTemplate(owner, async (endpoint) => {
        let first = true;
        await provide(async (token, flags, run) => {
          if (owner.exitCode !== null || owner.signalCode !== null)
            throw Error('Test database exited before gateway startup.');
          // The cold start still has one budget, not one per process.
          const startupMs = first
            ? Math.max(0, deadline - performance.now())
            : fixtureLimits.startupMs;
          first = false;
          const child = spawn(binary, flags, {
            cwd,
            env: {
              ...env,
              MELTICA_CONSOLE_DATABASE_ENDPOINT: endpoint,
              MELTICA_CONSOLE_TEST_TOKEN: token,
            },
            stdio: ['pipe', 'pipe', 'inherit'],
          });
          await withConsoleGateway(child, run, { ...fixtureLimits, startupMs });
        });
      });
    },
    { scope: 'worker', timeout: 60_000 },
  ],
  gateway: [
    async ({ startGateway, playwright, loseRestoreReceipt, loseStartReceipt }, provide) => {
      const token = randomUUID();
      // A worker can exit before it is able to close the fixture's stdin.
      const flags = ['-test.run=^TestConsoleGateway$', '-test.timeout=150s', '-console-stdio'];
      if (loseRestoreReceipt) flags.push('-lose-restore-receipt');
      if (loseStartReceipt) flags.push('-lose-start-receipt');
      await startGateway(token, flags, async ({ url, sourceUrl }) => {
        const probe = await playwright.request.newContext({ baseURL: url });
        try {
          const status = await probe.get('/transfers/status', { maxRedirects: 0, timeout: 5_000 });
          expect(await status.json()).toEqual({ enabled: true, history: true });
        } finally {
          await probe.dispose();
        }
        await provide({ url, token, sourceUrl });
      });
    },
    { timeout: 60000 },
  ],
  context: async ({ context, gateway }, provide) => {
    await context.route('**/*', async (route) => {
      const url = new URL(route.request().url());
      if (url.origin === gatewayOrigin) {
        await route.continue({ url: gateway.url + url.pathname + url.search });
      } else if (url.origin === consoleOrigin) {
        await route.continue();
      } else {
        await route.abort('blockedbyclient');
      }
    });
    await provide(context);
  },
});
export { expect };

export async function grant(page: Page, token: string) {
  await page.getByRole('button', { name: /Access ·/ }).click();
  await page.getByLabel('Gateway token', { exact: true }).fill(token);
  await page.getByRole('button', { name: 'Set token', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Access · token set' })).toBeVisible();
}

// A finished HTTP response can still be waiting for client-side parsing
// and a zero-delay render notification. Drain only the current instant:
// advancing first shifts the next poll and the expiry being measured.
export async function waitForPausedRender(page: Page, ready: () => Promise<boolean>) {
  const instant = await page.evaluate(() => Date.now());
  await expect.poll(async () => {
    await page.clock.runFor(0);
    return ready();
  }).toBe(true);
  expect(await page.evaluate(() => Date.now())).toBe(instant);
}

export async function discard(page: Page) {
  const confirm = page.getByRole('dialog', { name: 'Unsaved changes' });
  await expect(confirm).toBeVisible();
  await confirm.getByRole('button', { name: 'Discard changes' }).click();
  await expect(confirm).toBeHidden();
}
