import { afterEach, expect, it } from 'vitest';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { instanceSpecSchema } from './schemas';
import { beginReview } from './control';
import { setControlToken } from './http';
import { MissingOperationReceipt } from './errors';
import { updateInstance } from './instances';
import type { InstanceSnapshotResponse, InstanceSpec } from '@/lib/types';
afterEach(() => setControlToken(''));

it('uses the reviewed revision and returns the stopped replacement without auto-starting it', async () => {
  const revision = await beginReview();
  const root = 'http://127.0.0.1:8880/strategy/instances/example';
  const next = {
    id: 'example',
    strategy: {
      identifier: 'logging',
      selector: 'logging',
      contract: 2,
      hash: 'sha256:' + '2'.repeat(64),
      config: { dry_run: true },
    },
    scope: { test: { symbols: ['A-B'] } },
  } satisfies InstanceSpec;
  const previous: InstanceSnapshotResponse = {
    ...next,
    strategy: { ...next.strategy, hash: 'sha256:' + '1'.repeat(64) },
    originId: 'cd9b10fa-8b5e-45bd-80b0-7a9cfdb7d912',
    providers: ['test'],
    baseline: false,
    pendingStop: false,
    openOrders: 1,
    aggregatedSymbols: ['A-B'],
    running: true,
    links: {},
  };
  const originId = '37b73f53-5fc2-464a-849f-69afc8c20b41';
  let starts = 0;
  let change: Record<string, unknown> = {};
  server.use(
    http.put(root, async ({ request }) => {
      if (request.headers.get('authorization') !== 'Bearer test-tab')
        return HttpResponse.json({ error: 'unauthorized' }, { status: 401 });
      if (request.headers.get('X-Meltica-Revision') !== revision)
        return HttpResponse.json({ error: 'stale' }, { status: 412 });
      const spec = instanceSpecSchema.parse(await request.json());
      expect(spec).toEqual(next);
      const response: InstanceSnapshotResponse = {
        ...spec,
        strategy: { ...spec.strategy, ...next.strategy },
        originId,
        providers: ['test'],
        baseline: false,
        pendingStop: false,
        openOrders: 0,
        aggregatedSymbols: ['A-B'],
        running: false,
        links: {},
      };
      return HttpResponse.json({ ...response, ...change });
    }),
    http.post(root + '/start', () => {
      starts++;
      return HttpResponse.json({});
    }),
  );
  setControlToken('test-tab');
  await expect(updateInstance(previous, next, 'stale')).rejects.toMatchObject({ status: 412 });
  expect(await updateInstance(previous, next, revision)).toMatchObject({
    ...next,
    running: false,
    openOrders: 0,
    originId,
  });
  for (change of [
    { running: true },
    { originId: previous.originId },
    { openOrders: 1 },
    { pendingStop: true },
  ]) {
    await expect(updateInstance(previous, next, revision)).rejects.toBeInstanceOf(
      MissingOperationReceipt,
    );
  }
  expect(starts).toBe(0);
});
