import { journalHandlers } from './orders';
import { recentHistory } from './history';
import { controlHandlers } from './control';
import { transferHandlers } from './transfers';
import { simulationHandlers } from './simulations';
import { marketHandlers } from './markets';
import { http, HttpResponse } from 'msw';
import type { Provider, Strategy } from '@/lib/types';

const providers: Provider[] = [
  {
    name: 'binance-spot',
    adapter: 'binance',
    identifier: 'binance',
    instrumentCount: 0,
    instrumentRevision: '0c6571b0-6535-4913-98df-88486f7c00be',
    revision: 'provider-a',
    pendingStop: false,
    executionReady: false,
    credentialsConfigured: false,
    baseline: false,
    settings: {},
    running: true,
    status: 'running',
    startupError: undefined,
    dependentInstances: ['momentum-eur'],
    dependentInstanceCount: 1,
  },
];

const strategies: Strategy[] = [
  {
    name: 'momentum',
    displayName: 'Momentum',
    description: 'Demo strategy',
    tag: 'v1.0.0',
    config: [
      {
        name: 'lookback',
        type: 'duration',
        description: 'Window size',
        default: '5m',
        required: true,
      },
    ],
    events: ['Ticker'],
  },
];

const placedAt = Date.UTC(2026, 0, 1, 10, 0, 0, 100);

export const handlers = [
  ...journalHandlers,
  ...controlHandlers(),
  ...marketHandlers,
  ...simulationHandlers,
  ...transferHandlers,
  http.get('http://127.0.0.1:8880/providers/:name/balances', ({ params, request }) => {
    const asset = new URL(request.url).searchParams.get('asset');
    const snapshotAt = placedAt + (params.name === 'binance-spot' ? 100 : 600);
    const balances = [
      {
        provider: String(params.name),
        asset: 'USDT',
        total: '12',
        available: '10',
        snapshotAt,
        createdAt: snapshotAt,
        updatedAt: snapshotAt,
      },
    ].filter((row) => !asset || row.asset === asset);
    return recentHistory(request, 'balances', balances);
  }),
  http.get('http://127.0.0.1:8880/strategy/instances/:id/orders', ({ params, request }) => {
    const paramsIn = new URL(request.url).searchParams;
    const provider = paramsIn.get('provider'),
      states = paramsIn.getAll('state');
    const orders = [
      {
        id: '00000000-0000-4000-8000-000000000001',
        clientOrderId: '00000000000040008000000000000001',
        provider: 'binance-spot',
        strategyInstance: String(params.id),
        originId: 'bb6fbd04-4295-450e-a920-f69129260573',
        symbol: 'BTC-USDT',
        side: 'Buy',
        type: 'Limit',
        quantity: '1',
        price: '10',
        state: 'FILLED',
        placedAt,
        acknowledgedAt: placedAt + 1,
        completedAt: placedAt + 250,
        createdAt: placedAt,
        updatedAt: placedAt + 250,
      },
    ].filter(
      (row) =>
        (!provider || row.provider === provider) && (!states.length || states.includes(row.state)),
    );
    return recentHistory(request, 'orders', orders);
  }),
  http.get('http://127.0.0.1:8880/strategy/instances/:id/executions', ({ params, request }) => {
    const paramsIn = new URL(request.url).searchParams;
    const provider = paramsIn.get('provider'),
      orderId = paramsIn.get('orderId');
    const executions = [
      {
        orderId: '00000000-0000-4000-8000-000000000001',
        executionId: '1',
        provider: 'binance-spot',
        strategyInstance: String(params.id),
        originId: 'bb6fbd04-4295-450e-a920-f69129260573',
        quantity: '1',
        price: '10',
        tradedAt: placedAt + 250,
        createdAt: placedAt + 250,
      },
    ].filter(
      (row) => (!provider || row.provider === provider) && (!orderId || row.orderId === orderId),
    );
    return recentHistory(request, 'executions', executions);
  }),
  http.get('http://127.0.0.1:8880/providers', () => {
    return HttpResponse.json({ providers });
  }),
  http.get('http://127.0.0.1:8880/providers/:name', ({ params }) => {
    const provider = providers.find((entry) => entry.name === params.name);
    if (!provider) {
      return new HttpResponse(null, { status: 404 });
    }
    return HttpResponse.json({
      ...provider,
      instruments: [],
      adapter: {
        identifier: provider.identifier,
        displayName: 'Binance',
        venue: 'binance',
        description: 'Binance spot API',
        capabilities: ['spot'],
        settingsSchema: [],
      },
    });
  }),
  http.get('http://127.0.0.1:8880/strategies', () => {
    return HttpResponse.json({ strategies });
  }),
  http.get('http://127.0.0.1:8880/strategies/catalog/:name', ({ params }) => {
    const strategy = strategies.find((entry) => entry.name === params.name);
    if (!strategy) {
      return new HttpResponse(null, { status: 404 });
    }
    return HttpResponse.json(strategy);
  }),
];
