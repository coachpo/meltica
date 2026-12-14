import { gzipSync } from 'node:zlib';
import { expect, it } from 'vitest';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { MissingTaskReceipt, MissingOperationReceipt } from './errors';
import { contract, delistedContract } from '@/mocks/markets';
import {
  discoverMarkets,
  fetchFamilies,
  fetchInventory,
  fetchJobs,
  fetchMarket,
  fetchMarketEvents,
  fetchMarkets,
  fetchQuote,
  fetchReplay,
  marketInstrumentSchema,
  marketJobSchema,
  pointSchema,
  startMarketTask,
  stopJob,
} from './markets';

it('separates contracts from spot and protects exact sequence IDs', async () => {
  expect((await fetchFamilies({ venue: 'okx', segment: 'OPTION' })).families).toContain(
    'BTC-USD_UM',
  );
  expect(await discoverMarkets({ venue: 'okx', segment: 'SWAP' })).toEqual({ count: 1 });
  expect((await fetchMarkets({ q: 'BTC' })).items[0]).toEqual(contract);
  expect((await fetchMarket(contract.key)).face).toBe('0.01');
  expect(marketInstrumentSchema.safeParse({ ...contract, segment: 'SPOT' }).success).toBe(false);
  expect(
    pointSchema.parse({
      time: 10,
      received: 20,
      origin: 'stream',
      price: '10',
      sequence: '2350879277396574655',
    }).sequence,
  ).toBe('2350879277396574655');
  expect(await fetchQuote(contract.key)).toMatchObject({ ask: '12', bid: '11.9' });
});

it('keeps the last reported terms distinct from an absent listing and a missing timestamp', async () => {
  const historical = await fetchMarket(delistedContract.key);
  expect(historical).toEqual(delistedContract);
  expect(await fetchMarkets({ q: 'ETH', retired: true })).toEqual({
    items: [historical],
    total: 1,
  });
  expect(await fetchMarkets({ q: 'ETH' })).toEqual({ items: [], total: 0 });
  expect(
    marketInstrumentSchema.parse({ ...historical, retainedTermsAt: undefined }).retainedTermsAt,
  ).toBeUndefined();
  for (const retainedTermsAt of [0, historical.observedAt + 1]) {
    expect(marketInstrumentSchema.safeParse({ ...historical, retainedTermsAt }).success).toBe(
      false,
    );
  }
  expect(
    marketInstrumentSchema.safeParse({ ...contract, retainedTermsAt: contract.observedAt }).success,
  ).toBe(false);
});

it('keeps the filtered total on an empty tail page and rejects contradictory item counts', async () => {
  expect(await fetchMarkets({ q: 'btc', offset: 1 })).toEqual({ items: [], total: 1 });
  expect(await fetchMarkets({ segment: 'SPOT' })).toEqual({ items: [], total: 0 });
  await expect(fetchMarkets({ limit: 501 })).rejects.toMatchObject({ status: 400 });
  await expect(fetchMarkets({ offset: 2147483648 })).rejects.toMatchObject({ status: 400 });
  server.use(
    http.get('http://127.0.0.1:8880/markets/instruments', () =>
      HttpResponse.json({ items: [], total: 2 }),
    ),
  );
  await expect(fetchMarkets({ offset: 1 })).rejects.toThrow();
});

it('treats a gap differently from zero and does not silently export incomplete replays', async () => {
  const { window, id } = (await fetchJobs()).jobs[0];
  const page = await fetchMarketEvents(window);
  expect(page.items[0].quantity).toBe('0');
  expect(page.gaps).toEqual([{ from: window.from + 60000, to: window.to }]);
  expect((await fetchInventory()).series[0].count).toBe(1);
  expect((await startMarketTask({ kind: 'history', payload: window })).state).toBe('queued');
  expect(
    (await startMarketTask({ kind: 'record', payload: { key: contract.key, feed: 'trades' } }))
      .kind,
  ).toBe('record');
  expect((await stopJob(id)).status).toBe('stopping');
  const exported = await fetchReplay(window);
  expect(exported.text).toContain('"complete":true');
  expect(exported.gaps).toEqual(page.gaps);
  server.use(
    http.get('http://127.0.0.1:8880/markets/replay', () => HttpResponse.text('{"point":{}}')),
  );
  await expect(fetchReplay(window)).rejects.toThrow('interrupted');
});

it('checks compressed replay bytes before the header, gap and completion checks', async () => {
  const { window } = (await fetchJobs()).jobs[0];
  const header = { instrument: contract, window, gaps: [{ from: window.from, to: window.to }] };
  const text =
    [JSON.stringify(header), JSON.stringify({ gap: header.gaps[0] }), '{"complete":true}'].join(
      '\r\n',
    ) + '\r\n';
  const encoded = gzipSync(text);
  let bytes = encoded;
  const offers: string[] = [];
  server.use(
    http.get('http://127.0.0.1:8880/markets/replay', ({ request }) => {
      offers.push(request.headers.get('Accept') ?? '');
      return HttpResponse.arrayBuffer(Uint8Array.from(bytes).buffer, {
        headers: { 'Content-Type': 'application/gzip' },
      });
    }),
  );
  await expect(fetchReplay(window)).resolves.toEqual({ text, gaps: header.gaps });
  bytes = encoded.subarray(0, -1);
  await expect(fetchReplay(window)).rejects.toThrow('Unable to read the compressed response.');
  bytes = gzipSync(text.replace('"complete":true', '"complete":false'));
  await expect(fetchReplay(window)).rejects.toThrow('Replay was interrupted.');
  bytes = gzipSync(text.replace(contract.key, 'other:SPOT:X'));
  await expect(fetchReplay(window)).rejects.toThrow('Replay metadata');
  expect(offers).toEqual(Array(4).fill('application/gzip, application/x-ndjson'));
});

it('rejects mismatched and truncated replay envelopes, then returns the original valid bytes', async () => {
  const { window } = (await fetchJobs()).jobs[0];
  const rows = (await fetchReplay(window)).text.trimEnd().split('\n');
  const header = JSON.parse(rows[0]);
  const complete = rows.at(-1)!;
  let text = complete;
  server.use(http.get('http://127.0.0.1:8880/markets/replay', () => HttpResponse.text(text)));
  for (const partial of [
    complete,
    '',
    rows.slice(0, -1).join('\n'),
    rows.join('\n').slice(0, -3),
  ]) {
    text = partial;
    await expect(fetchReplay(window)).rejects.toThrow('Replay was interrupted.');
  }
  for (const mismatch of [
    { ...header, instrument: delistedContract },
    { ...header, window: { ...window, key: delistedContract.key } },
    { ...header, window: { ...window, feed: 'trades' } },
    { ...header, window: { ...window, from: window.from - 60000 } },
    { ...header, window: { ...window, to: window.to + 60000 } },
    { ...header, gaps: null },
    { ...header, gaps: [{ from: window.to, to: window.to + 1 }] },
  ]) {
    text = [JSON.stringify(mismatch), ...rows.slice(1)].join('\n');
    await expect(fetchReplay(window)).rejects.toThrow('Replay metadata');
  }
  text = rows.join('\r\n') + '\r\n';
  expect(await fetchReplay(window)).toEqual({ text, gaps: header.gaps });
});

it('requires a coverage field without equating unknown with checked gaps', async () => {
  const queued = (await fetchJobs()).jobs[0];
  expect(queued.gaps).toBeNull();
  expect(marketJobSchema.safeParse({ ...queued, gaps: undefined }).success).toBe(false);
  expect(marketJobSchema.parse({ ...queued, gaps: [] }).gaps).toEqual([]);
});

it('reconciles an unconfirmed archive request only by the launch id and complete interval', async () => {
  const original = (await fetchJobs()).jobs[0];
  const { window } = original;
  let posted = 0,
    launch = '';
  const base = 'http://127.0.0.1:8880/markets';
  let response = 'other';
  server.use(
    http.post(base + '/history', ({ request }) => {
      posted++;
      launch = request.headers.get('X-Meltica-Launch-ID')!;
      return HttpResponse.json(
        { ...original, launchId: launch, window: { ...window, from: window.from + 60000 } },
        { status: 202 },
      );
    }),
    http.get(base + '/jobs', () => {
      const candidate = { ...original, launchId: launch };
      const variants = {
        other: [{ ...candidate, launchId: '11111111-2222-4333-8444-555555555555' }],
        series: [{ ...candidate, window: { ...window, key: 'okx:SWAP:BTC-USD-SWAP' } }],
        feed: [{ ...candidate, window: { ...window, feed: 'trades' } }],
        kind: [{ ...candidate, kind: 'paper' }],
        start: [{ ...candidate, window: { ...window, from: window.from + 1 } }],
        end: [{ ...candidate, window: { ...window, to: window.to + 1 } }],
        ambiguous: [candidate, { ...candidate, id: '11111111-2222-4333-8444-555555555555' }],
        exact: [candidate],
      };
      return HttpResponse.json({ jobs: variants[response as keyof typeof variants] });
    }),
  );
  for (const name of ['other', 'series', 'feed', 'kind', 'start', 'end', 'ambiguous']) {
    response = name;
    await expect(startMarketTask({ kind: 'history', payload: window })).rejects.toBeInstanceOf(
      MissingTaskReceipt,
    );
  }
  response = 'exact';
  const restored = await startMarketTask({ kind: 'history', payload: window });
  expect(restored.launchId).toBe(launch);
  expect(restored.id).toBe(original.id);
  expect(posted).toBe(8);
});

it('distinguishes rejection, lost acceptance and an unconfirmed stop', async () => {
  const base = 'http://127.0.0.1:8880/markets';
  const original = (await fetchJobs()).jobs[0];
  const { window } = original;
  let reads = 0,
    writeCount = 0;
  server.use(
    http.post(base + '/history', () => {
      if (writeCount++ === 0)
        return HttpResponse.json({ error: 'range not valid' }, { status: 400 });
      return HttpResponse.error();
    }),
    http.get(base + '/jobs', () => {
      reads++;
      return HttpResponse.json({ jobs: [] });
    }),
    http.delete(base + '/jobs/:id', () =>
      HttpResponse.json({ status: 'stopping' }, { status: 200 }),
    ),
  );
  await expect(startMarketTask({ kind: 'history', payload: window })).rejects.toMatchObject({
    status: 400,
  });
  expect(reads).toBe(0);
  await expect(startMarketTask({ kind: 'history', payload: window })).rejects.toBeInstanceOf(
    MissingTaskReceipt,
  );
  expect(reads).toBe(1);
  expect(writeCount).toBe(2);
  await expect(stopJob(original.id)).rejects.toBeInstanceOf(MissingOperationReceipt);
});

it('separates paper feed status from execution and handles a saving conflict as a rejection', async () => {
  const jobs = (await fetchJobs()).jobs;
  const held = jobs.find((j) => j.kind === 'paper' && j.state === 'suspended');
  expect(held?.feedState).toBe('streaming');
  const idle = jobs.find((j) => j.feedState === 'listening');
  expect(idle).toMatchObject({
    kind: 'paper',
    state: 'waiting',
    received: 0,
    written: 0,
    pages: 0,
  });
  expect(idle?.latest).toBeUndefined();
  expect(marketJobSchema.safeParse({ ...held, feedState: 'running' }).success).toBe(false);
  const saving = jobs.find((j) => j.state === 'saving');
  expect(saving).toBeDefined();
  await expect(stopJob(saving!.id)).rejects.toMatchObject({
    status: 409,
    message: 'simulation is saving its result and can no longer be stopped',
  });
});
