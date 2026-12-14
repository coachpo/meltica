import { documentResponse } from './compressed';
import { unexpectedArguments } from './no-arguments';
import { http, HttpResponse } from 'msw';
import type { MarketJob, SimulationReport, SimulationSubmission } from '@/lib/types';
import { contract } from './markets';
const base = 'http://127.0.0.1:8880/simulations';
const key = contract.key;
const id = '10203040-1020-4000-8000-102030405060';
const time = Date.UTC(2026, 0, 1);
const sequence = String(time - 60000);
const hash = 'sha256:' + '1'.repeat(64);
const window = { key, feed: '1m', from: time - 120000, to: time };
const parameters = {
  cash: '1000',
  base: '0',
  makerBps: '0',
  takerBps: '0',
  halfSpreadBps: '0',
  slippageBps: '0',
  participationPct: '100',
  maintenanceBps: '40',
  settlementBps: '0',
  orderLatencyMs: 0,
  dataLatencyMs: 0,
  maxAgeMs: 5000,
  leverage: 1,
};
const balance = {
  cash: '1000',
  free: '999',
  frozen: '0',
  position: '1',
  heldUnits: '0',
  entry: '100',
  margin: '1',
  maintenance: '0.004',
  equity: '1000',
  pnl: '0',
  realized: '0',
  unrealized: '0',
  fees: '0',
  funding: '0',
};
const audit = { equity: '1000', pnl: '0', maxDrawdownPct: '0', currency: 'USDT' };
const reference = {
  position: '1',
  pnl: '0',
  realized: '0',
  funding: '0',
  fees: '0',
  drawdownPct: '0',
  equity: '1000',
};
export const localReport: SimulationReport = {
  header: {
    id,
    mode: 'backtest',
    key,
    feed: '1m',
    strategy: 'momentum',
    hash,
    tag: 'v1',
    state: 'complete',
    started: time,
    finished: time + 5,
    first: time - 60000,
    last: time,
    observations: 2,
    orders: 1,
    fills: 1,
    ...audit,
  },
  modelVersion: 'event-book/6',
  inputHash: hash,
  instrument: contract,
  request: { window, contract: 1, selector: 'momentum', config: {}, seed: 7, parameters },
  result: {
    currency: 'USDT',
    initialEquity: '1000',
    maxDrawdownPct: '0',
    balance,
    orders: [
      {
        id: 'sim-00000001',
        side: 'BUY',
        type: 'MARKET',
        quantity: '1',
        sent: time - 60000,
        due: time - 60000,
        state: 'FILLED',
        filled: '1',
        average: '100',
      },
    ],
    fills: [
      {
        id: 'fill-00000001',
        orderId: 'sim-00000001',
        time,
        sequence,
        price: '100',
        side: 'BUY',
        quantity: '1',
        liquidity: 'taker',
        fee: '0',
        feeAsset: 'USDT',
      },
    ],
    account: [{ kind: 'FILLED', time, orderId: 'sim-00000001', fillId: 'fill-00000001', balance }],
    curve: [
      {
        kind: 'market',
        time: time - 60000,
        sequence: String(window.from),
        price: '99',
        mark: '99',
        volume: '0',
        ...reference,
        position: '0',
      },
      { kind: 'market', time, sequence, price: '100', mark: '100', volume: '1', ...reference },
    ],
  },
  gaps: [],
  references: [],
  logs: [],
  logCount: 0,
};
const expiringKey = 'okx:FUTURES:BTC-USD_UM-260102';
export const settlingReport: SimulationReport = {
  ...localReport,
  header: {
    ...localReport.header,
    id: '10203040-1020-4000-8000-102030405061',
    mode: 'paper',
    key: expiringKey,
    state: 'settling',
    feed: 'trades',
    started: time - 120000,
    finished: undefined,
  },
  instrument: {
    ...contract,
    key: expiringKey,
    segment: 'FUTURES',
    category: 'future',
    nativeId: 'BTC-USD_UM-260102',
    expires: time + 1,
    feeds: ['1m', 'mark1m', 'delivery', 'trades'],
  },
  request: { ...localReport.request, window: { key: expiringKey, feed: 'trades', from: 0, to: 0 } },
};
export const simulationHandlers = [
  http.get(base, ({ request }) => {
    const params = new URL(request.url).searchParams;
    const search = (params.get('q') ?? '').trim().toLowerCase();
    const mode = params.get('mode'),
      state = params.get('state');
    const order = params.get('sort') ?? 'started',
      sign = params.get('direction') === 'asc' ? 1 : -1;
    const offset = Number(params.get('offset') ?? 0),
      limit = Number(params.get('limit') ?? 25);
    if (
      !Number.isInteger(limit) ||
      !Number.isInteger(offset) ||
      limit < 1 ||
      limit > 100 ||
      offset < 0
    )
      return HttpResponse.json(
        { error: 'invalid simulation filters or pagination' },
        { status: 400 },
      );
    const rows = [localReport.header, settlingReport.header]
      .filter(
        (h) =>
          (!mode || mode === h.mode) &&
          (!state || (state === 'active' ? !h.finished : state === h.state)) &&
          [h.key, h.strategy, h.tag, h.hash, h.id].some((value) =>
            value.toLowerCase().includes(search),
          ),
      )
      .sort((a, b) => {
        const cmp =
          order === 'market'
            ? a.key.localeCompare(b.key)
            : order === 'strategy'
              ? a.strategy.localeCompare(b.strategy)
              : order === 'fills'
                ? a.fills - b.fills
                : a.started - b.started;
        return cmp * sign || b.started - a.started || a.id.localeCompare(b.id);
      });
    return HttpResponse.json({
      runs: rows.slice(offset, offset + limit),
      total: rows.length,
      active: rows.filter((h) => !h.finished).length,
    });
  }),
  http.get(base + '/:id', async ({ params, request }) => {
    const headers = { Vary: 'Accept, Accept-Encoding' };
    if (params.id === settlingReport.header.id)
      return HttpResponse.json(settlingReport, { headers });
    if (params.id !== id)
      return HttpResponse.json({ error: 'simulation not found' }, { status: 404, headers });
    return documentResponse(request, JSON.stringify(localReport), 'application/json');
  }),
  http.post(base + '/:mode', async ({ params, request }) => {
    const { window, observedAt, contract } = (await request.json()) as SimulationSubmission;
    if (contract !== undefined && contract !== localReport.request.contract)
      return HttpResponse.json(
        { error: 'registered script uses a different contract' },
        { status: 409 },
      );
    if (observedAt !== localReport.instrument.observedAt)
      return HttpResponse.json(
        { error: 'instrument terms changed; reload and review them again' },
        { status: 409 },
      );
    const job: MarketJob = {
      kind: String(params.mode),
      launchId: request.headers.get('X-Meltica-Launch-ID') ?? undefined,
      id,
      window,
      started: time,
      updated: time,
      state: 'queued',
      received: 0,
      written: 0,
      pages: 0,
      reconnects: 0,
      repairs: 0,
      gaps: null,
    };
    return HttpResponse.json(job, { status: 202 });
  }),
  http.post(base + '/:id/orders', () =>
    HttpResponse.json({ id: 'sim-00000002', status: 'queued' }, { status: 202 }),
  ),
  http.post(
    base + '/:id/orders/:order/cancel',
    async ({ params, request }) =>
      (await unexpectedArguments(request)) ??
      HttpResponse.json({ id: params.order, status: 'queued' }, { status: 202 }),
  ),
];
