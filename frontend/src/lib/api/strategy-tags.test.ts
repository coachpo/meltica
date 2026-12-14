import { webcrypto } from 'node:crypto';
import { beforeEach, afterEach, it, expect, vi } from 'vitest';
import { digest } from '@/mocks/sources';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { controlHandlers } from '@/mocks/control';
import { setControlToken } from './http';
import { IncompleteRefresh } from './refresh-receipt';
import { MissingOperationReceipt } from './errors';
import { beginReview } from './control';
import { createInstance } from './instances';
import {
  IncompleteCleanup,
  assignStrategyTag,
  deleteStrategyTag,
  deleteStrategyModule,
  exportStrategyRegistry,
  fetchStrategyModule,
  fetchStrategyModuleSource,
  refreshStrategyCatalog,
} from './strategies';
import { instanceSpecSchema, strategyRegistryExportSchema } from './schemas';
beforeEach(() => server.use(...controlHandlers()));
afterEach(() => {
  setControlToken('');
  vi.unstubAllGlobals();
});
const newAlias = { previousHash: '', outcomes: [] };
it('rejects aliases that would resolve to an unrelated bare pin before any lookup or refresh', async () => {
  const initial = await exportStrategyRegistry();
  const hash = initial.registry.sha256.tags.latest;
  const tag = 'B'.repeat(64);
  const body = { hash, refresh: true as const, registryRevision: initial.registryRevision };
  await expect(
    assignStrategyTag('sha256', 'review', body, await beginReview(), newAlias),
  ).rejects.toMatchObject({ status: 401 });
  setControlToken('test-tab');
  await expect(
    assignStrategyTag('sha256', tag, body, await beginReview(), newAlias),
  ).rejects.toMatchObject({
    status: 400,
  });
  expect(await exportStrategyRegistry()).toEqual(initial);
  const review = await beginReview();
  expect(await assignStrategyTag('sha256', 'review', body, review, newAlias)).toMatchObject({
    hash,
    tag: 'review',
    previousHash: '',
    refresh: true,
  });
  await expect(assignStrategyTag('sha256', 'second', body, review, newAlias)).rejects.toMatchObject(
    {
      status: 412,
    },
  );
  initial.registry.sha256.tags[tag] = hash;
  expect(strategyRegistryExportSchema.safeParse(initial).success).toBe(false);
});

it('does not silently drop a JSON mapping key during review or re-export', () => {
  const data = JSON.parse(
    '{"registryRevision":"review","registry":{"demo":{"tags":{"__proto__":"revision","latest":"revision"},"hashes":{"revision":{"tag":"v1","path":"demo.js","contract":1,"origin":{"kind":"local"}}}}},"usage":[]}',
  );
  expect(strategyRegistryExportSchema.safeParse(data).success).toBe(false);
  const scope = JSON.parse('{"one":{"symbols":["BTC-USDT"]},"__proto__":{"symbols":["ETH-USDT"]}}');
  expect(
    instanceSpecSchema.safeParse({
      id: 'test',
      strategy: { identifier: 'demo', config: { dry_run: true } },
      scope,
    }).success,
  ).toBe(false);
});

it('binds a catalog reload to the staged manifest, and instance creation to provider review', async () => {
  setControlToken('test-tab');
  const initial = await exportStrategyRegistry();
  const version = await beginReview();
  const request = {
    id: 'review',
    strategy: { identifier: 'sha256', config: { dry_run: true } },
    scope: { 'binance-spot': { symbols: ['BTC-USDT'] } },
  };
  await assignStrategyTag(
    'sha256',
    'after-preview',
    { hash: initial.registry.sha256.tags.latest, registryRevision: initial.registryRevision },
    version,
    newAlias,
  );
  await expect(
    refreshStrategyCatalog({ registryRevision: initial.registryRevision }, await beginReview(), []),
  ).rejects.toMatchObject({ status: 412 });
  const current = await exportStrategyRegistry();
  expect(
    (
      await refreshStrategyCatalog(
        { registryRevision: current.registryRevision },
        await beginReview(),
        [],
      )
    ).status,
  ).toBe('refreshed');
  await expect(createInstance(request, version)).rejects.toMatchObject({ status: 412 });
  expect(await createInstance(request, await beginReview())).toMatchObject({
    id: request.id,
    scope: request.scope,
    running: false,
  });
});

it('does not interpret null target lists or a null refresh switch as a wider operation', async () => {
  setControlToken('test-tab');
  const before = await exportStrategyRegistry();
  for (const [method, path, body] of [
    ['POST', 'refresh', { registryRevision: before.registryRevision, strategies: null }],
    ['POST', 'refresh', { registryRevision: before.registryRevision, hashes: null }],
    ['PUT', 'modules/sha256/tags/new', { hash: before.registry.sha256.tags.latest, refresh: null }],
    ['PUT', 'modules/sha256/tags/new?refresh=false', { hash: before.registry.sha256.tags.latest }],
  ] as const) {
    const response = await fetch('http://127.0.0.1:8880/strategies/' + path, {
      method,
      headers: {
        Authorization: 'Bearer test-tab',
        'Content-Type': 'application/json',
        'X-Meltica-Revision': await beginReview(),
      },
      body: JSON.stringify(body),
    });
    expect(response.status).toBe(400);
  }
  expect(await exportStrategyRegistry()).toEqual(before);
});

it('reads source as exact UTF-8 bytes, including BOM and CRLF, and rejects lossy decoding', async () => {
  const source = '\ufeff// 版本\r\nmodule.exports={};\r\n';
  const pin = { name: 'valid', hash: digest(source) };
  const path = 'http://127.0.0.1:8880/strategies/modules/:name/source';
  const reply = (body: Uint8Array<ArrayBuffer>) =>
    server.use(
      http.get(path, ({ params }) => {
        expect(params.name).toBe('valid@' + pin.hash);
        return HttpResponse.arrayBuffer(body.buffer, {
          headers: {
            'Content-Type': 'text/plain; charset=utf-8',
            'Content-Disposition': 'attachment',
            'X-Content-Type-Options': 'nosniff',
          },
        });
      }),
    );
  vi.stubGlobal('crypto', webcrypto);
  reply(new TextEncoder().encode(source));
  await expect(fetchStrategyModuleSource(pin)).resolves.toBe(source);
  reply(new Uint8Array([0x2f, 0x2f, 0xff]));
  await expect(fetchStrategyModuleSource(pin)).rejects.toThrow('UTF-8');
  for (const other of [source.slice(1), source.replaceAll('\r\n', '\n'), source + ' ']) {
    reply(new TextEncoder().encode(other));
    await expect(fetchStrategyModuleSource(pin)).rejects.toThrow('SHA-256');
  }
  vi.stubGlobal('crypto', {});
  await expect(fetchStrategyModuleSource(pin)).rejects.toThrow('Web Crypto');
});

it('requires a complete 200 receipt for the exact reviewed runtime pins and unmatched selectors', async () => {
  setControlToken('test-tab');
  const path = 'http://127.0.0.1:8880/strategies/refresh';
  const old = 'sha256:' + '1'.repeat(64),
    next = 'sha256:' + '2'.repeat(64);
  const input = { registryRevision: 'rev', strategies: ['demo', 'sha256:stable'] };
  const first = {
    selector: 'demo',
    reason: 'refreshed' as const,
    strategy: 'demo',
    previousHash: old,
    hash: next,
    instances: ['one'],
  };
  const second = {
    selector: 'demo',
    reason: 'refreshed' as const,
    strategy: 'demo',
    previousHash: old,
    hash: next,
    instances: ['two'],
  };
  const unmatched = { selector: 'sha256:stable', reason: 'unmatched' as const };
  const expected = [first, second, unmatched];
  const send = () => refreshStrategyCatalog(input, 'rev', expected);
  const ok = { status: 'partial_refresh', results: [second, unmatched, first] };
  let calls = 0;
  const serve = (body: unknown, status = 200) =>
    server.use(
      http.post(path, async ({ request }) => {
        calls++;
        expect(await request.json()).toEqual(input);
        return typeof body === 'string'
          ? new HttpResponse(body, { status, headers: { 'Content-Type': 'application/json' } })
          : HttpResponse.json(body as object, { status });
      }),
    );
  serve(ok);
  await expect(send()).resolves.toEqual(ok);
  for (const body of [
    { status: 'error', results: expected },
    { status: 'partial_refresh' },
    { status: 'refreshed', results: expected },
    { ...ok, results: [] },
    { ...ok, results: [first, first, unmatched] },
    { ...ok, results: [first, second, { ...unmatched, selector: 'unrelated' }] },
    { ...ok, results: [second, unmatched, { ...first, hash: old }] },
    { ...ok, results: [second, unmatched, { ...first, instances: ['one', 'extra'] }] },
    { ...ok, results: [second, unmatched, { ...first, reason: 'retired' }] },
    { ...ok, results: [second, unmatched, { ...first, previousHash: undefined }] },
    { ...ok, results: [second, first, { ...unmatched, hash: 'sha256:stable' }] },
    '{"status":"partial_refresh","results":',
  ]) {
    const before = calls;
    serve(body);
    await expect(send()).rejects.toBeInstanceOf(MissingOperationReceipt);
    expect(calls - before).toBe(1);
  }
  serve(ok, 202);
  await expect(send()).rejects.toBeInstanceOf(MissingOperationReceipt);
  serve({ error: 'runtime may have changed' }, 500);
  await expect(send()).rejects.toBeInstanceOf(MissingOperationReceipt);
  serve({ error: 'the registry or dependencies changed' }, 412);
  await expect(send()).rejects.toMatchObject({ status: 412 });
});

it('interprets a normalized but unmatched sha256 alias as a selector, not a resulting pin', async () => {
  setControlToken('test-tab');
  const { registryRevision } = await exportStrategyRegistry();
  const revision = await beginReview();
  const row = { selector: 'sha256:stable', reason: 'unmatched' as const };
  const result = await refreshStrategyCatalog(
    { registryRevision, strategies: [row.selector, row.selector] },
    revision,
    [row],
  );
  expect(result).toEqual({ status: 'partial_refresh', results: [row] });
});

it('does not confirm a contradictory tag change or an acknowledged but unexpected deletion', async () => {
  setControlToken('test-tab');
  const hash = 'sha256:' + '1'.repeat(64);
  const other = 'sha256:' + '2'.repeat(64);
  const path = 'http://127.0.0.1:8880/strategies/modules/demo';
  server.use(
    http.put(path + '/tags/release', () =>
      HttpResponse.json({
        status: 'tag_assigned',
        strategy: 'demo',
        tag: 'release',
        hash: other,
        previousHash: '',
        refresh: true,
      }),
    ),
    http.delete(path + '/tags/release', () =>
      HttpResponse.json({
        status: 'tag_deleted',
        strategy: 'demo',
        tag: 'other',
        hash,
        allowOrphan: false,
      }),
    ),
    http.delete(path, () => HttpResponse.json({ status: 'error' })),
  );
  await expect(
    assignStrategyTag('demo', 'release', { hash, registryRevision: 'approved' }, 'checked', {
      previousHash: '',
      outcomes: [],
    }),
  ).rejects.toBeInstanceOf(MissingOperationReceipt);
  await expect(
    deleteStrategyTag('demo', 'release', undefined, 'checked', hash),
  ).rejects.toBeInstanceOf(MissingOperationReceipt);
  await expect(deleteStrategyModule('demo', 'checked', [hash])).rejects.toBeInstanceOf(
    MissingOperationReceipt,
  );
});

it('verifies resolved and unresolved effects together before displaying a partial outcome', async () => {
  setControlToken('test-tab');
  const url = 'http://127.0.0.1:8880/strategies/refresh';
  const old = 'sha256:' + '1'.repeat(64),
    next = 'sha256:' + '2'.repeat(64);
  const good = {
    selector: 'probe',
    strategy: 'probe',
    hash: next,
    previousHash: old,
    instances: ['ready'],
    reason: 'refreshed' as const,
  };
  const pending = { ...good, instances: ['needs-duration'] };
  const issue = {
    instance: 'needs-duration',
    selector: 'probe',
    previousHash: old,
    stage: 'configuration',
    setting: 'wait',
  };
  const observed = { tagAssigned: false, issues: [issue], results: [good] };
  const reply = (details: unknown) =>
    server.use(
      http.post(url, () =>
        HttpResponse.json(
          { status: 'error', error: 'refresh_incomplete', message: 'Catalog reloaded.', details },
          { status: 409 },
        ),
      ),
    );
  const send = () =>
    refreshStrategyCatalog({ registryRevision: 'approved' }, 'approved', [pending, good]);
  reply(observed);
  await expect(send()).rejects.toBeInstanceOf(IncompleteRefresh);
  await expect(send()).rejects.toMatchObject({ effects: observed });
  for (const partial of [
    { ...observed, tagAssigned: true },
    { ...observed, issues: [] },
    { ...observed, results: [] },
    { ...observed, issues: [{ ...issue, instance: 'ready' }] },
    { ...observed, issues: [{ ...issue, previousHash: next }] },
    { ...observed, issues: [{ ...issue, stage: 'stop' }] },
    { ...observed, issues: [{ ...issue, stage: 'unknown' }] },
    { ...observed, issues: [{ ...issue, value: 'unexpected' }] },
  ]) {
    reply(partial);
    await expect(send()).rejects.toBeInstanceOf(MissingOperationReceipt);
  }
});

it('confirms that the module is gone even when local cleanup was incomplete', async () => {
  server.use(...controlHandlers({ cleanupIncomplete: true }));
  setControlToken('test-tab');
  const hash = (await exportStrategyRegistry()).registry.sha256.tags.latest;
  const revision = await beginReview();
  const erase = () => deleteStrategyModule('sha256', revision, [hash]);
  const outcome = erase();
  await expect(outcome).rejects.toBeInstanceOf(IncompleteCleanup);
  await expect(outcome).rejects.toMatchObject({
    removal: { selector: 'sha256', remainingHashes: [hash] },
  });
  expect((await exportStrategyRegistry()).registry).not.toHaveProperty('sha256');
  await expect(erase()).rejects.toMatchObject({ status: 412 });
});

it('does not present an unreviewed digest or ambiguous cleanup receipt as a confirmed removal', async () => {
  setControlToken('test-tab');
  const hash = 'sha256:' + '1'.repeat(64),
    alien = 'sha256:' + '2'.repeat(64);
  const selector = 'sample@' + hash;
  for (const details of [
    { selector, remainingHashes: [] },
    { selector, remainingHashes: [alien] },
    { selector, remainingHashes: [hash, hash] },
    { selector: 'sample', remainingHashes: [hash] },
    { selector, remainingHashes: [hash], path: 'local data' },
  ]) {
    server.use(
      http.delete('http://127.0.0.1:8880/strategies/modules/:name', () =>
        HttpResponse.json(
          {
            status: 'error',
            error: 'revision_cleanup_incomplete',
            message: 'Check the listed files.',
            details,
          },
          { status: 409 },
        ),
      ),
    );
    await expect(deleteStrategyModule(selector, 'approved', [hash])).rejects.toBeInstanceOf(
      MissingOperationReceipt,
    );
  }
});

it('requires a different, loaded successor before presenting a multi-revision default removal', async () => {
  const latest = 'sha256:' + '1'.repeat(64),
    next = 'sha256:' + '2'.repeat(64);
  const revision = (hash: string, tag: string) => ({
    hash,
    tag,
    contract: 1,
    origin: { kind: 'local' },
    size: 42,
    path: 'sample/' + hash.slice(7) + '/sample.js',
  });
  const reply = (latestReplacementHash?: string) =>
    server.use(
      http.get('http://127.0.0.1:8880/strategies/modules/sample', () =>
        HttpResponse.json({
          ...revision(latest, 'v1'),
          file: 'sample.js',
          name: 'sample',
          sourceRestricted: false,
          selectedRevisionHash: latest,
          selectedRevisionTag: 'v1',
          tags: ['latest', 'v1'],
          tagAliases: { latest, v1: latest, v2: next },
          revisions: [revision(latest, 'v1'), revision(next, 'v2')],
          metadata: {
            name: 'sample',
            displayName: 'Sample',
            description: 'Counter',
            config: [],
            events: ['Trade'],
          },
          latestReplacementHash,
        }),
      ),
    );
  reply(next);
  await expect(fetchStrategyModule('sample')).resolves.toMatchObject({
    latestReplacementHash: next,
  });
  for (const invalid of [undefined, latest, 'other', 'sha256:' + '3'.repeat(64)]) {
    reply(invalid);
    await expect(fetchStrategyModule('sample')).rejects.toThrow();
  }
});
