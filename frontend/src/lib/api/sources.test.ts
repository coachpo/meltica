import { webcrypto } from 'node:crypto';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { controlHandlers } from '@/mocks/control';
import { script } from '@/mocks/sources';
import { beginReview } from './control';
import { MissingOperationReceipt } from './errors';
import { requestJson, setControlToken } from './http';
import {
  addSource,
  listSources,
  readSource,
  readSourceScript,
  registerSource,
  removeSource,
  reviewSource,
  syncSource,
} from './sources';
import { snapshotSchema, validRepository } from './source-schemas';
import { exportStrategyRegistry } from './strategies';

const base = 'http://127.0.0.1:8880/strategies/sources';

beforeEach(() => {
  server.use(...controlHandlers());
  vi.stubGlobal('crypto', webcrypto);
  setControlToken('test-tab');
});
afterEach(() => {
  setControlToken('');
  vi.unstubAllGlobals();
});

it('rejects credentials without sending them to the gateway', async () => {
  for (const address of [
    'https://git.example/unit',
    'user@host:project/example',
    'ssh://user@[::1]:22/dir',
    'file:///tmp/sandbox',
  ])
    expect(validRepository(address)).toBe(true);
  let requests = 0;
  server.use(
    http.post(base, () => {
      requests++;
      return HttpResponse.json({});
    }),
  );
  for (const address of [
    'file://remote/data',
    'http://host/example',
    'git://host/example',
    'https://user@host/x',
    'ssh://user:a@host/x',
    'u:pw@host:x',
    'git@host:x?ref=2',
    'file:///tmp/a#main',
    'https://host/x?',
    'https://git.example.invalid:99999/demo',
    'ssh://user@host:0/repo',
  ]) {
    await expect(addSource({ repositoryUrl: address })).rejects.toThrow();
  }
  expect(requests).toBe(0);
});
it('reads exact inert bytes, binds all review versions and retains provenance after removal', async () => {
  setControlToken('');
  await expect(listSources()).rejects.toMatchObject({ status: 401 });
  setControlToken('test-tab');
  const initial = await addSource({ repositoryUrl: 'file:///tmp/example', ref: 'main' });
  expect(initial.syncRevision).toBe(0);
  expect((await readSource(initial.id)).revisions).toEqual([]);
  const first = await syncSource(initial);
  expect(first.ref).toBe('refs/heads/main');
  const view = await readSource(initial.id);
  const offer = view.revisions[0];
  expect(view.contracts).toEqual([1, 2]);
  expect((await listSources()).contracts).toEqual(view.contracts);
  expect(offer.registered).toBe(false);
  expect(await readSourceScript(initial.id, first.commit!, offer)).toBe(script);
  const review = await reviewSource(view, [offer], []);
  expect(review.plan.claims).toEqual([offer.name]);
  const second = await syncSource(first);
  await expect(registerSource(review)).rejects.toMatchObject({ status: 409 });
  expect((await readSource(initial.id)).revisions[0].registered).toBe(false);
  const next = await readSource(initial.id);
  const accepted = await reviewSource(next, next.revisions, []);
  expect((await registerSource(accepted)).key).toBe(accepted.plan.key);
  const installed = (await readSource(initial.id)).revisions[0];
  expect(installed.registered).toBe(true);
  expect(installed.registeredContract).toBe(offer.contract);
  await expect(removeSource(first, await beginReview())).rejects.toMatchObject({ status: 409 });
  await removeSource(second, await beginReview());
  expect((await listSources()).sources).toEqual([]);
  const receipt = await exportStrategyRegistry();
  expect(receipt.registry[offer.name].hashes[offer.hash].origin).toMatchObject({
    kind: 'git',
    id: initial.id,
    ref: first.ref,
    commit: second.commit,
  });
});
it('does not confirm another commit, an inconsistent contract or a changed response body', async () => {
  const source = await syncSource(await addSource({ repositoryUrl: 'file:///tmp/other' }));
  const view = await readSource(source.id);
  const offer = view.revisions[0];
  for (const revisions of [
    [offer, offer],
    [{ ...offer, compatible: false }],
    [{ ...offer, registered: true }],
    [{ ...offer, registeredContract: 1 }],
    [{ ...offer, contract: 2, registered: true, registeredContract: 1, compatible: true }],
    [{ ...offer, aliases: [] }],
  ]) {
    expect(snapshotSchema.safeParse({ ...view, revisions }).success).toBe(false);
  }
  const ready = await reviewSource(view, [offer], []);
  const endpoint = base + '/' + source.id;
  let writes = 0;
  server.use(
    http.get(endpoint + '/script', () => HttpResponse.text('changed')),
    http.post(endpoint + '/review', () =>
      HttpResponse.json({ ...ready.plan, source: { ...source, commit: '2'.repeat(40) } }),
    ),
    http.post(endpoint + '/register', () => {
      writes++;
      return HttpResponse.json({ ...ready.plan, key: 'sha256:' + '1'.repeat(64) });
    }),
  );
  await expect(readSourceScript(source.id, source.commit!, offer)).rejects.toThrow('SHA-256');
  await expect(reviewSource(view, [offer], [])).rejects.toMatchObject({ status: 409 });
  await expect(registerSource(ready)).rejects.toBeInstanceOf(MissingOperationReceipt);
  expect(writes).toBe(1);
});

it('does not use a replacement token after a delayed precondition read', async () => {
  const source = await addSource({ repositoryUrl: 'file:///tmp/first' });
  let posts = 0;
  server.use(
    http.get('http://127.0.0.1:8880/control/revision', () => {
      setControlToken('');
      setControlToken('test-tab');
      return HttpResponse.json({ revision: 'new', contextState: 'ready' });
    }),
    http.post(base + '/:id/sync', () => {
      posts++;
      return HttpResponse.json({});
    }),
  );
  await expect(syncSource(source)).rejects.toMatchObject({ status: 412 });
  expect(posts).toBe(0);
});
it('requires a 204 for removal instead of trusting arbitrary successful status codes', async () => {
  const source = await addSource({ repositoryUrl: 'file:///tmp/second' });
  server.use(http.delete(base + '/:id', () => HttpResponse.json({ status: 'error' })));
  await expect(removeSource(source, await beginReview())).rejects.toBeInstanceOf(
    MissingOperationReceipt,
  );
  expect((await listSources()).sources).toEqual([source]);
});

it('requires the complete name and latest changes, and the same reviewed receipt', async () => {
  const source = await syncSource(await addSource({ repositoryUrl: 'file:///tmp/plan' }));
  const view = await readSource(source.id),
    endpoint = base + '/' + source.id;
  const approved = await reviewSource(view, view.revisions, []);
  const { plan } = approved;
  for (const patch of [
    { claims: [] },
    { claims: ['other'] },
    { aliases: plan.aliases.filter((a) => a.tag !== 'latest') },
    { aliases: plan.aliases.filter((a) => a.tag === 'latest') },
    { aliases: [], kept: plan.aliases },
    { aliases: plan.aliases.map((a) => ({ ...a, name: 'other' })) },
  ]) {
    server.use(http.post(endpoint + '/review', () => HttpResponse.json({ ...plan, ...patch })));
    await expect(reviewSource(view, view.revisions, [])).rejects.toMatchObject({ status: 409 });
  }
  server.use(
    http.post(endpoint + '/register', () =>
      HttpResponse.json({
        ...plan,
        revisions: plan.revisions.map((r) => ({ ...r, name: 'other' })),
      }),
    ),
  );
  await expect(registerSource(approved)).rejects.toBeInstanceOf(MissingOperationReceipt);
});

it('recognizes explicit supported script APIs without assuming intermediate versions or rebinding a hash', async () => {
  const source = await syncSource(await addSource({ repositoryUrl: 'file:///tmp/versions' }));
  const view = await readSource(source.id);
  const offer = view.revisions[0];
  const parse = (versions: number[], change: Partial<typeof offer>) =>
    snapshotSchema.safeParse({ ...view, contracts: versions, revisions: [{ ...offer, ...change }] })
      .success;
  expect(parse([1, 2], { contract: 2, compatible: true })).toBe(true);
  expect(parse([1, 3], { contract: 2, compatible: true })).toBe(false);
  expect(parse([1, 3], { contract: 2, compatible: false })).toBe(true);
  expect(
    parse([1, 2], { contract: 2, compatible: false, registered: true, registeredContract: 1 }),
  ).toBe(true);
  expect(parse([1, 1], {})).toBe(false);
  expect(parse([], {})).toBe(false);
});

it('does not remove a subscription or retire another review for a contradicting body', async () => {
  const source = await addSource({ repositoryUrl: 'file:///tmp/one-review' });
  const revision = await beginReview();
  await expect(
    requestJson({
      path: '/strategies/sources/' + source.id,
      method: 'DELETE',
      headers: { 'X-Meltica-Revision': revision },
      searchParams: { syncRevision: source.syncRevision },
      body: { confirm: false },
    }),
  ).rejects.toMatchObject({
    status: 400,
    payload: { error: 'action does not accept body fields' },
  });
  expect((await listSources()).sources).toEqual([source]);
  expect(await beginReview()).toBe(revision);
  await removeSource(source, revision);
  expect((await listSources()).sources).toEqual([]);
});

it('does not present a snapshot range as a full revision even if all bytes arrived', async () => {
  const source = await syncSource(await addSource({ repositoryUrl: 'file:///tmp/bytes' }));
  const { revisions } = await readSource(source.id);
  const bytes = new TextEncoder().encode(script);
  server.use(
    http.get(base + '/' + source.id + '/script', () =>
      HttpResponse.arrayBuffer(bytes.buffer, {
        status: 206,
        headers: {
          'Content-Type': 'text/plain; charset=utf-8',
          'Content-Range': `bytes 0-${bytes.length - 1}/${bytes.length}`,
        },
      }),
    ),
  );
  await expect(readSourceScript(source.id, source.commit!, revisions[0])).rejects.toMatchObject({
    status: 206,
  });
});
