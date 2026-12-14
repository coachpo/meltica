import { documentResponse } from './compressed';
import { unexpectedArguments } from './no-arguments';
import { http, HttpResponse } from 'msw';
import type {
  MarketInstrument,
  MarketJob,
  MarketPoint,
  MarketSeries,
  MarketWindow,
} from '@/lib/types';

const base = 'http://127.0.0.1:8880/markets';
const stamp = Date.UTC(2026, 0, 1);
const key = 'okx:SWAP:BTC-USDT-SWAP';
export const contract: MarketInstrument = {
  key,
  venue: 'okx',
  segment: 'SWAP',
  family: 'BTC-USDT',
  nativeId: 'BTC-USDT-SWAP',
  state: 'live',
  listed: true,
  observedAt: stamp,
  category: 'perpetual',
  base: 'BTC',
  quote: 'USDT',
  settle: 'USDT',
  contractType: 'linear',
  face: '0.01',
  faceCurrency: 'BTC',
  multiplier: '1',
  tick: '0.1',
  minimum: '0.01',
  step: '0.01',
  feeds: ['1m', 'trades', 'funding', 'mark1m'],
  model: 'future',
};
export const delistedContract: MarketInstrument = {
  ...contract,
  key: 'okx:SWAP:ETH-USDT-SWAP',
  nativeId: 'ETH-USDT-SWAP',
  base: 'ETH',
  family: 'ETH-USDT',
  listed: false,
  observedAt: stamp + 60000,
  retainedTermsAt: stamp,
};
const candle: MarketPoint = {
  time: stamp,
  received: stamp + 60001,
  sequence: String(stamp),
  origin: 'okx:history-candles',
  price: '12',
  quantity: '0',
  open: '12',
  high: '12',
  low: '12',
};
const series = { key, feed: '1m' };
const window = { ...series, from: stamp, to: stamp + 120000 };
const job: MarketJob = {
  kind: 'history',
  id: '10203040-1020-4000-8000-102030405066',
  started: stamp,
  updated: stamp,
  received: 0,
  written: 0,
  state: 'queued',
  pages: 0,
  repairs: 0,
  reconnects: 0,
  gaps: null,
  window,
};
const suspended: MarketJob = {
  ...job,
  id: '11403522-0f65-45f6-8d55-aa4eb6bf4068',
  kind: 'paper',
  window: { key, feed: 'trades', from: 0, to: 0 },
  state: 'suspended',
  feedState: 'streaming',
};
const quiet: MarketJob = {
  ...suspended,
  id: 'e3ea33e2-9049-461b-b4bc-08e9cb08faa0',
  window: { ...suspended.window, key: 'okx:OPTION:BTC-USD-261213-48000-C' },
  state: 'waiting',
  feedState: 'listening',
};
const saving: MarketJob = {
  ...job,
  id: '21ea10f2-4c36-4973-9479-640c7810a3f0',
  kind: 'backtest',
  state: 'saving',
};
const missing = () =>
  HttpResponse.json({ status: 'error', error: 'market not in local catalog' }, { status: 404 });
export const marketHandlers = [
  http.get(base + '/families', () => HttpResponse.json({ families: ['BTC-USD', 'BTC-USD_UM'] })),
  http.get(base + '/instruments', ({ request }) => {
    const params = new URL(request.url).searchParams;
    const limit = Number(params.get('limit') || 50);
    const offset = Number(params.get('offset') || 0);
    if (
      !Number.isInteger(limit) ||
      limit < 1 ||
      limit > 500 ||
      !Number.isInteger(offset) ||
      offset < 0 ||
      offset > 2147483647
    )
      return HttpResponse.json({ status: 'error', error: 'invalid page bounds' }, { status: 400 });
    const rows = [contract, delistedContract].filter(
      (item) =>
        (item.listed || params.get('retired') === 'true') &&
        (['venue', 'segment', 'family', 'category'] as const).every(
          (k) => !params.get(k) || params.get(k) === item[k],
        ) &&
        item.nativeId.toLowerCase().includes((params.get('q') ?? '').trim().toLowerCase()),
    );
    return HttpResponse.json({
      items: rows.slice(offset, offset + limit),
      total: rows.length,
    });
  }),
  http.get(base + '/instrument', ({ request }) => {
    const requested = new URL(request.url).searchParams.get('key');
    const item = [contract, delistedContract].find((candidate) => candidate.key === requested);
    return item ? HttpResponse.json(item) : missing();
  }),
  http.post(base + '/discover', () => HttpResponse.json({ count: 1 })),
  http.get(base + '/quote', () =>
    HttpResponse.json({
      key,
      time: stamp,
      received: stamp + 20,
      bid: '11.9',
      ask: '12',
      bidSize: '1',
      askSize: '0.1',
    }),
  ),
  http.get(base + '/inventory', () =>
    HttpResponse.json({
      series: [{ ...series, first: stamp, last: stamp, count: 1 }],
      bytes: 4096,
    }),
  ),
  http.get(base + '/events', () =>
    HttpResponse.json({
      ...window,
      items: [candle],
      gaps: [{ from: stamp + 60000, to: window.to }],
    }),
  ),
  http.get(base + '/replay', ({ request }) =>
    documentResponse(
      request,
      [
        JSON.stringify({
          instrument: contract,
          window,
          gaps: [{ from: stamp + 60000, to: window.to }],
        }),
        JSON.stringify({ point: candle, availableAt: stamp + 60000 }),
        JSON.stringify({ gap: { from: stamp + 60000, to: window.to } }),
        JSON.stringify({ complete: true }),
      ].join('\n'),
      'application/x-ndjson',
      Number(new URL(request.url).searchParams.get('speed')) === 0,
    ),
  ),
  http.get(base + '/jobs', () => HttpResponse.json({ jobs: [job, suspended, saving, quiet] })),
  http.post(base + '/record', async ({ request }) => {
    const payload = (await request.json()) as MarketSeries;
    return HttpResponse.json(
      {
        ...job,
        launchId: request.headers.get('X-Meltica-Launch-ID') ?? undefined,
        kind: 'record',
        window: { ...payload, from: 0, to: 0 },
      },
      { status: 202 },
    );
  }),
  http.post(base + '/history', async ({ request }) =>
    HttpResponse.json(
      {
        ...job,
        launchId: request.headers.get('X-Meltica-Launch-ID') ?? undefined,
        window: (await request.json()) as MarketWindow,
      },
      { status: 202 },
    ),
  ),
  http.delete(base + '/jobs/:id', async ({ params, request }) => {
    const invalid = await unexpectedArguments(request);
    if (invalid) return invalid;
    return params.id === saving.id
      ? HttpResponse.json(
          { error: 'simulation is saving its result and can no longer be stopped' },
          { status: 409 },
        )
      : HttpResponse.json({ status: 'stopping' }, { status: 202 });
  }),
];
