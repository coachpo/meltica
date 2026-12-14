import { afterEach, expect, it } from 'vitest';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { exampleOrder, exampleFill } from '@/mocks/orders';
import { fetchJournal, fetchJournalExecutions } from './orders';
import { fetchInstanceOrders, fetchInstanceExecutions } from './instances';
import { fetchProviderBalances } from './providers';
import { listTransfers } from './transfers';
import { setControlToken } from './http';
afterEach(() => setControlToken(''));

it('reads late fills through their immutable order origin without falling back to the reused name', async () => {
  const q = { offset: 0, limit: 10, archived: true, originId: exampleOrder.originId };
  await expect(fetchJournal(q)).rejects.toMatchObject({ status: 401 });
  setControlToken('test-tab');
  expect((await fetchJournal(q)).orders).toEqual([exampleOrder]);
  expect((await fetchJournal({ ...q, state: ['PENDING', 'PARTIAL'] })).orders).toEqual([]);
  expect((await fetchJournalExecutions(exampleOrder.id, 0, 10)).executions).toEqual([exampleFill]);
  const another = '26b0b856-574c-4461-a313-f144e3347cdd';
  expect((await fetchJournal({ ...q, originId: another })).orders).toEqual([]);
  server.use(
    http.get('http://127.0.0.1:8880/orders', () =>
      HttpResponse.json({ orders: [exampleOrder], offset: 0, more: false }),
    ),
    http.get('http://127.0.0.1:8880/orders/:id/executions', () =>
      HttpResponse.json({ executions: [exampleFill], offset: 0, more: false }),
    ),
  );
  await expect(fetchJournal({ ...q, originId: another })).rejects.toThrow();
  await expect(fetchJournalExecutions(another, 0, 10)).rejects.toThrow();
});

it('refuses history for another provider even when the origin and order match', async () => {
  const base = 'http://127.0.0.1:8880';
  const originId = exampleOrder.originId!;
  const id = exampleOrder.strategyInstance;
  const provider = 'Desk  A';
  const filters = { originId, provider };
  server.use(
    http.get(base + '/strategy/instances/:id/orders', () =>
      HttpResponse.json({
        orders: [{ ...exampleOrder, provider: 'Desk A', retiredAt: undefined }],
        count: 1,
      }),
    ),
    http.get(base + '/strategy/instances/:id/executions', () =>
      HttpResponse.json({
        executions: [{ ...exampleFill, provider: 'Desk A' }],
        count: 1,
      }),
    ),
    http.get(base + '/providers/:name/balances', () =>
      HttpResponse.json({
        balances: [
          {
            provider: 'Desk A',
            asset: 'USDT',
            total: '10',
            available: '10',
            snapshotAt: 1,
            createdAt: 1,
            updatedAt: 1,
          },
        ],
        count: 1,
      }),
    ),
  );
  expect((await fetchInstanceOrders(id, { ...filters, provider: 'Desk A' })).orders).toHaveLength(
    1,
  );
  expect(
    (await fetchInstanceExecutions(id, { ...filters, provider: 'Desk A' })).executions,
  ).toHaveLength(1);
  expect((await fetchProviderBalances('Desk A')).balances).toHaveLength(1);
  await expect(fetchInstanceOrders(id, filters)).rejects.toThrow();
  await expect(fetchInstanceExecutions(id, filters)).rejects.toThrow();
  await expect(fetchProviderBalances(provider)).rejects.toThrow();
});

it('distinguishes a journal offset from the bounded recent history count', async () => {
  setControlToken('test-tab');
  const end = 2147483647;
  const queries = [
    (offset: number, limit: number) => fetchJournal({ offset, limit }),
    (offset: number, limit: number) => fetchJournalExecutions(exampleOrder.id, offset, limit),
    (offset: number, limit: number) => listTransfers({ offset, limit }),
  ];
  for (const get of queries) {
    await expect(get(end, 200)).resolves.toMatchObject({ offset: end, more: false });
    await expect(get(end + 1, 200)).rejects.toMatchObject({ status: 400 });
    await expect(get(0, 201)).rejects.toMatchObject({ status: 400 });
  }
  const originId = exampleOrder.originId!;
  for (const recent of [
    (limit: number) => fetchProviderBalances('binance-spot', { limit }),
    (limit: number) => fetchInstanceOrders('recent', { originId, limit }),
    (limit: number) => fetchInstanceExecutions('recent', { originId, limit }),
  ]) {
    await expect(recent(0)).rejects.toMatchObject({ status: 400 });
    await expect(recent(501)).resolves.toMatchObject({ count: 1 });
  }
});
