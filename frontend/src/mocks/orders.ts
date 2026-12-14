import { http, HttpResponse } from 'msw';
import { journalPage } from './history';
import type { OrderRecord, ExecutionRecord } from '@/lib/types';

export const exampleOrder: OrderRecord = {
  id: 'bf2553aa-aa4b-4c64-b730-fbb8d94e2758',
  clientOrderId: 'bf2553aaaa4b4c64b730fbb8d94e2758',
  originId: 'bb6fbd04-4295-450e-a920-f69129260573',
  provider: 'binance-spot',
  strategyInstance: 'reused-name',
  strategy: 'momentum',
  symbol: 'BTC-USDT',
  side: 'Buy',
  type: 'Market',
  quantity: '0.0001',
  state: 'FILLED',
  placedAt: 1700000000000,
  createdAt: 1700000000000,
  retiredAt: 1700000000200,
  updatedAt: 1700000000500,
};
export const exampleFill: ExecutionRecord = {
  provider: exampleOrder.provider,
  orderId: exampleOrder.id,
  strategyInstance: exampleOrder.strategyInstance,
  originId: exampleOrder.originId,
  executionId: '0.0001',
  quantity: '0.0001',
  price: '50000',
  tradedAt: 1700000000500,
  createdAt: 1700000000500,
};
const root = 'http://127.0.0.1:8880/orders';
const denied = () =>
  HttpResponse.json({ error: 'missing or invalid bearer token' }, { status: 401 });
export const journalHandlers = [
  http.get(root, ({ request }) => {
    if (request.headers.get('authorization') !== 'Bearer test-tab') return denied();
    const q = new URL(request.url).searchParams;
    const states = q.getAll('state');
    const orders = [exampleOrder].filter(
      (r) =>
        (!q.has('orderId') || q.get('orderId') === r.id) &&
        (!q.has('originId') || q.get('originId') === r.originId) &&
        (!states.length || states.includes(r.state)),
    );
    return journalPage(request, 'orders', orders);
  }),
  http.get(root + '/:id/executions', ({ request, params }) => {
    if (request.headers.get('authorization') !== 'Bearer test-tab') return denied();
    return journalPage(request, 'executions', params.id === exampleOrder.id ? [exampleFill] : []);
  }),
];
