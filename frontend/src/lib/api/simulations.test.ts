import { gzipSync } from 'node:zlib';
import { ZodError } from 'zod';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { MissingOperationReceipt } from './errors';
import { expect, it, vi } from 'vitest';
import { localReport, settlingReport } from '@/mocks/simulations';
import {
  getSimulation,
  listSimulations,
  launchSimulation,
  paperAction,
  simulationSchema,
} from './simulations';

const detailURL = 'http://127.0.0.1:8880/simulations/' + localReport.header.id;

it('negotiates the compressed report without a second request or a different schema', async () => {
  const calls: string[] = [];
  server.use(
    http.get(detailURL, ({ request }) => {
      calls.push(request.headers.get('Accept') ?? '');
      const report = { ...localReport, logs: ['以原始精度读取 · BTC-USDT'], logCount: 1 };
      return zipped(JSON.stringify(report));
    }),
  );
  const r = await getSimulation(localReport.header.id);
  expect(calls).toEqual(['application/gzip, application/json']);
  expect(r.logs).toEqual(['以原始精度读取 · BTC-USDT']);
  expect(r.result).toEqual(localReport.result);
});

function zipped(content: string | Uint8Array, truncate = false) {
  const data = gzipSync(content);
  const bytes = Uint8Array.from(truncate ? data.subarray(0, -1) : data);
  return HttpResponse.arrayBuffer(bytes.buffer, {
    headers: { 'Content-Type': 'application/gzip' },
  });
}

it('rejects compressed data with a missing trailer, invalid UTF-8, wrong ID or changed ledger', async () => {
  let respond = () => zipped(JSON.stringify(localReport), true);
  server.use(http.get(detailURL, () => respond()));
  const get = () => getSimulation(localReport.header.id);
  await expect(get()).rejects.toThrow('Unable to read the compressed response.');
  respond = () => zipped(Uint8Array.of(0xff));
  await expect(get()).rejects.toThrow('Invalid UTF-8');
  respond = () => zipped('{');
  await expect(get()).rejects.toThrow('Invalid JSON response');
  respond = () => zipped(JSON.stringify(settlingReport));
  await expect(get()).rejects.toBeInstanceOf(ZodError);
  respond = () =>
    zipped(JSON.stringify({ ...localReport, header: { ...localReport.header, fills: 0 } }));
  await expect(get()).rejects.toBeInstanceOf(ZodError);
});

it('matches only offered document types, not quoted parameter text', async () => {
  const offer = String.raw`application/json, text/plain;note="a\", application/gzip, b"`;
  for (const [accept, contentType] of [
    [offer, 'application/json'],
    [offer + ', application/gzip', 'application/gzip'],
    ['application/json, application/gzip;q=0', 'application/json'],
  ]) {
    const response = await fetch(detailURL, { headers: { Accept: accept } });
    expect(response.status).toBe(200);
    expect(response.headers.get('Content-Type')).toContain(contentType);
    await response.arrayBuffer();
  }
});

it('uses JSON if the browser lacks streaming decompression', async () => {
  const seen: string[] = [];
  server.use(
    http.get(detailURL, ({ request }) => {
      seen.push(request.headers.get('Accept') ?? '');
      return HttpResponse.json(localReport);
    }),
  );
  vi.stubGlobal('DecompressionStream', undefined);
  try {
    await expect(getSimulation(localReport.header.id)).resolves.toEqual(localReport);
    expect(seen).toHaveLength(1);
    expect(seen[0]).not.toContain('application/gzip');
  } finally {
    vi.unstubAllGlobals();
  }
});

it('links a queued job to the same instrument, revision and complete ledger', async () => {
  const payload = { ...localReport.request, observedAt: localReport.instrument.observedAt };
  await expect(
    launchSimulation({
      mode: 'backtest',
      payload: { ...payload, observedAt: payload.observedAt + 1 },
    }),
  ).rejects.toMatchObject({ status: 409 });
  await expect(
    launchSimulation({ mode: 'backtest', payload: { ...payload, contract: 2 } }),
  ).rejects.toMatchObject({ status: 409 });
  const job = await launchSimulation({ mode: 'backtest', payload });
  expect(job.state).toBe('queued');
  expect((await listSimulations()).runs[0]).toEqual(localReport.header);
  const r = await getSimulation(job.id);
  expect(r.request.contract).toBe(1);
  expect(r.result.curve[0].volume).toBe('0');
  expect(r.result.fills[0].sequence).toBe(r.result.curve[1].sequence);
  expect(r.result.account[0].balance).toEqual(r.result.balance);
  expect(
    simulationSchema.safeParse({ ...r, header: { ...r.header, key: 'okx:SPOT:BTC-USDT' } }).success,
  ).toBe(false);
  expect(simulationSchema.safeParse({ ...r, result: { ...r.result, fills: [] } }).success).toBe(
    false,
  );
  await expect(getSimulation('missing')).rejects.toMatchObject({ status: 404 });
});
it('queues an explicit action against the paper path and preserves its order ID', async () => {
  const { id } = await launchSimulation({
    mode: 'paper',
    payload: {
      ...localReport.request,
      observedAt: localReport.instrument.observedAt,
      window: { key: localReport.instrument.key, feed: 'trades', from: 0, to: 0 },
    },
  });
  const order = await paperAction({
    id,
    intent: { type: 'LIMIT', side: 'SELL', quantity: '1', price: '100' },
  });
  expect(order).toEqual({ id: 'sim-00000002', status: 'queued' });
  expect(await paperAction({ id, cancel: order.id })).toEqual(order);
});

it('reads the original decimal syntax accepted for simulation inputs', () => {
  const request = {
    ...localReport.request,
    parameters: { ...localReport.request.parameters, cash: '1.0e3', makerBps: '.5' },
  };
  expect(simulationSchema.parse({ ...localReport, request }).request.parameters).toEqual(
    request.parameters,
  );
});

it('keeps an expired paper account provisional while the final exchange value is pending', async () => {
  const provisional = await getSimulation(settlingReport.header.id);
  expect(provisional.header.state).toBe('settling');
  expect(provisional.header.finished).toBeUndefined();
  expect(
    simulationSchema.safeParse({
      ...provisional,
      header: { ...provisional.header, finished: provisional.header.started + 500000 },
    }).success,
  ).toBe(false);
  const config = JSON.parse('{"__proto__":"lost"}');
  expect(
    simulationSchema.safeParse({ ...provisional, request: { ...provisional.request, config } })
      .success,
  ).toBe(false);
});

it('searches and sorts the selection before cutting pages and keeps unfinished counts', async () => {
  const oldest = await listSimulations({ sort: 'started', direction: 'asc', limit: 1 });
  expect(oldest).toEqual({ total: 2, active: 1, runs: [settlingReport.header] });
  expect(await listSimulations({ limit: 1, offset: 1 })).toEqual(oldest);
  expect(await listSimulations({ q: '_um-', mode: 'paper', state: 'active' })).toEqual({
    total: 1,
    active: 1,
    runs: [settlingReport.header],
  });
  expect(await listSimulations({ q: '%', offset: 1 })).toEqual({ total: 0, active: 0, runs: [] });
  expect(await listSimulations({ q: 'MOMENTUM', state: 'complete', offset: 1 })).toEqual({
    total: 1,
    active: 0,
    runs: [],
  });
});

it('does not trust an unrelated order id or treat a lost order reply as a rejection', async () => {
  const id = localReport.header.id,
    base = 'http://127.0.0.1:8880/simulations/' + id + '/orders';
  let posts = 0;
  server.use(
    http.post(base, () => {
      posts++;
      return HttpResponse.error();
    }),
    http.post(base + '/:order/cancel', () => {
      posts++;
      return HttpResponse.json({ status: 'queued', id: 'another' }, { status: 202 });
    }),
  );
  await expect(
    paperAction({ id, intent: { type: 'MARKET', side: 'BUY', quantity: '1' } }),
  ).rejects.toBeInstanceOf(MissingOperationReceipt);
  await expect(paperAction({ id, cancel: 'original' })).rejects.toBeInstanceOf(
    MissingOperationReceipt,
  );
  expect(posts).toBe(2);
});

it('identifies the public feed without promoting a suspended book or a finished report', () => {
  const source = { ...settlingReport.header, state: 'suspended', feedState: 'listening' };
  const current = simulationSchema.parse({ ...settlingReport, header: source });
  expect(current.header).toMatchObject({ state: 'suspended', feedState: 'listening' });
  for (const change of [
    { mode: 'backtest' },
    { finished: source.started + 1 },
    { state: 'saving' },
    { state: 'settling' },
    { feedState: 'running' },
  ]) {
    expect(
      simulationSchema.safeParse({ ...settlingReport, header: { ...source, ...change } }).success,
    ).toBe(false);
  }
});
