import { expect, it } from 'vitest';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { MissingOperationReceipt } from './errors';
import {
  startInstance,
  stopInstance,
  deleteInstance,
  createInstance,
  updateInstance,
  fetchInstance,
} from './instances';
import type { InstanceSnapshotResponse, InstanceSpec } from '@/lib/types';

const root = 'http://127.0.0.1:8880/strategy/instances';

it.each([
  ['start', 'foo', 'review-1', startInstance],
  ['stop', 'bar', 'review-2', stopInstance],
] as const)(
  'posts only the reviewed %s and accepts the matching acknowledgement',
  async (action, id, revision, send) => {
    const row = { id, action, status: 'ok' };
    const calls: string[] = [];
    let reply: Record<string, unknown> = { ...row };
    let status = 200;
    server.use(
      http.post(root + '/' + id + '/' + action, async ({ request }) => {
        expect(await request.text()).toBe('');
        calls.push(request.headers.get('X-Meltica-Revision') ?? '');
        return HttpResponse.json(reply, { status });
      }),
    );
    await expect(send(id, revision)).resolves.toEqual(row);
    for (const wrong of [
      { id: 'other' },
      { status: 'failed' },
      { action: action === 'start' ? 'stop' : 'start' },
      { error: 'not applied' },
    ]) {
      reply = { ...row, ...wrong };
      await expect(send(id, revision)).rejects.toBeInstanceOf(MissingOperationReceipt);
    }
    reply = row;
    status = 202;
    await expect(send(id, revision)).rejects.toBeInstanceOf(MissingOperationReceipt);
    expect(calls).toEqual(Array(6).fill(revision));
  },
);

it('requires a removal receipt for this instance, not an empty body or a different resource', async () => {
  const id = 'old';
  let result: Record<string, unknown> = {};
  let status = 200;
  let deletions = 0;
  server.use(
    http.delete(root + '/' + id, async ({ request }) => {
      expect(await request.text()).toBe('');
      expect(request.headers.get('X-Meltica-Revision')).toBe('seen');
      deletions++;
      return status === 204 ? new HttpResponse(null, { status }) : HttpResponse.json(result);
    }),
  );
  result = { id, status: 'removed' };
  await expect(deleteInstance(id, 'seen')).resolves.toBeUndefined();
  for (result of [
    { id: 'other', status: 'removed' },
    { id, status: 'ok' },
    { status: 'removed' },
    { id, status: 'removed', error: 'failed' },
  ]) {
    await expect(deleteInstance(id, 'seen')).rejects.toBeInstanceOf(MissingOperationReceipt);
  }
  status = 204;
  await expect(deleteInstance(id, 'seen')).rejects.toBeInstanceOf(MissingOperationReceipt);
  expect(deletions).toBe(6);
});

const spec = {
  id: 'one',
  strategy: {
    identifier: 'meter',
    selector: 'meter:Stable',
    hash: 'sha256:' + '1'.repeat(64),
    contract: 2,
    config: { scale: '0.01', dry_run: true, options: [{ first: 1, second: true }] },
  },
  scope: { desk: { symbols: ['A-B', 'C-D'] } },
} satisfies InstanceSpec;
const created: InstanceSnapshotResponse = {
  ...spec,
  strategy: {
    ...spec.strategy,
    tag: '1.0',
    config: { options: [{ second: true, first: 1 }], dry_run: true, scale: '0.01' },
  },
  originId: '61c17f65-f349-41c4-b5ac-e4c7c25e9a1f',
  openOrders: 0,
  pendingStop: false,
  running: false,
  baseline: false,
  scope: { desk: { symbols: ['C-D', 'A-B'] } },
  providers: ['desk'],
  aggregatedSymbols: ['A-B', 'C-D'],
  links: {},
};

it('does not open a different instance or start a review against it', async () => {
  let item: Record<string, unknown> = created;
  server.use(http.get(root + '/one', () => HttpResponse.json(item)));
  await expect(fetchInstance('one')).resolves.toEqual(created);
  for (const change of [
    { id: 'two' },
    { aggregatedSymbols: ['OTHER'] },
    { providers: ['other'] },
    { running: true, pendingStop: true },
  ]) {
    item = { ...created, ...change };
    await expect(fetchInstance('one')).rejects.toThrow();
  }
});

it('checks the applied pin, accepted configuration, scope and stopped owner in a creation receipt', async () => {
  let item: Record<string, unknown> = created;
  let status = 201;
  server.use(http.post(root, () => HttpResponse.json(item, { status })));
  await expect(createInstance(spec, 'review')).resolves.toEqual(created);
  for (const change of [
    { id: 'two' },
    { running: true },
    { openOrders: 1 },
    { pendingStop: true },
    { baseline: true },
    ...[
      { hash: 'sha256:' + '3'.repeat(64) },
      { contract: 1 },
      { selector: 'meter:stable' },
      { identifier: 'other' },
      { config: { ...spec.strategy.config, dry_run: false } },
      { config: { ...spec.strategy.config, options: [{ first: 1, second: false }] } },
    ].map((patch) => ({ strategy: { ...created.strategy, ...patch } })),
    { scope: { desk: { symbols: ['A-B'] } }, aggregatedSymbols: ['A-B'] },
  ]) {
    item = { ...created, ...change };
    await expect(createInstance(spec, 'review')).rejects.toBeInstanceOf(MissingOperationReceipt);
  }
  item = created;
  status = 200;
  await expect(createInstance(spec, 'review')).rejects.toBeInstanceOf(MissingOperationReceipt);
});

it('does not follow a moved alias on a settings-only edit with an implicit pin', async () => {
  const before = { ...created, strategy: { ...created.strategy, selector: 'meter:Stable' } };
  const update = {
    ...spec,
    strategy: { identifier: 'meter', config: { dry_run: true, scale: '0.03' } },
  };
  const kept = { ...before, strategy: { ...before.strategy, config: update.strategy.config } };
  let response = kept;
  server.use(http.put(root + '/one', () => HttpResponse.json(response)));
  await expect(updateInstance(before, update, 'revision')).resolves.toEqual(kept);
  const explicit = { ...update, strategy: { ...update.strategy, selector: 'meter:Stable' } };
  await expect(updateInstance(before, explicit, 'revision')).resolves.toEqual(kept);
  response = {
    ...kept,
    originId: crypto.randomUUID(),
    strategy: { ...kept.strategy, hash: 'sha256:' + '5'.repeat(64) },
  };
  await expect(updateInstance(before, explicit, 'revision')).rejects.toBeInstanceOf(
    MissingOperationReceipt,
  );
});
