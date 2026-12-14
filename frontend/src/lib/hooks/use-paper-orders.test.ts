import { afterEach, expect, it, vi } from 'vitest';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { createQueryClient } from '@/lib/react-query';
import { MissingOperationReceipt, UnsentOperation } from '@/lib/api/errors';
import { dispatchPaper } from './use-paper-orders';
import { barrier } from '../../../scripts/testing/barrier';

const base = 'http://127.0.0.1:8880/simulations/';
const first = '00000000-1111-4222-8333-000000000001';
const second = '00000000-1111-4222-8333-000000000002';
const intent = { type: 'LIMIT', side: 'BUY', quantity: '0.373', price: '71.008' } as const;
const order = (id = first) => ({ id, intent, beforeSend: () => {} });
const queued = (id: string) => HttpResponse.json({ status: 'queued', id }, { status: 202 });

afterEach(() => {
  vi.restoreAllMocks();
  window.sessionStorage.clear();
});

it('blocks another entry for a pending or lost receipt, not a second run or a known cancellation', async () => {
  const client = createQueryClient();
  const entered = barrier();
  const response = barrier();
  let calls = 0;
  let body: unknown;
  server.use(
    http.post(base + first + '/orders', async ({ request }) => {
      calls++;
      body = await request.json();
      entered.release();
      await response.ready;
      return HttpResponse.error();
    }),
    http.post(base + second + '/orders', () => queued('other')),
    http.post(base + first + '/orders/known/cancel', () => queued('known')),
  );
  const action = dispatchPaper(client, order());
  try {
    await entered.ready;
    expect(body).toEqual(intent);
    expect(sessionStorage.length).toBe(1);
    const marker = sessionStorage.key(0)!;
    expect(marker.endsWith(':' + first)).toBe(true);
    expect(sessionStorage.getItem(marker)).toBe('sent');
    await expect(dispatchPaper(client, order())).rejects.toBeInstanceOf(UnsentOperation);
    await expect(dispatchPaper(client, order(second))).resolves.toEqual({
      id: 'other',
      status: 'queued',
    });
    await expect(
      dispatchPaper(client, { id: first, cancel: 'known', beforeSend: () => {} }),
    ).resolves.toEqual({ id: 'known', status: 'queued' });
    expect(sessionStorage.getItem(marker)).toBe('sent');
  } finally {
    response.release();
  }
  await expect(action).rejects.toBeInstanceOf(MissingOperationReceipt);
  await expect(dispatchPaper(client, order())).rejects.toBeInstanceOf(UnsentOperation);
  await expect(dispatchPaper(createQueryClient(), order())).rejects.toBeInstanceOf(UnsentOperation);
  expect(calls).toBe(1);
});

it('does not record an unsent instruction and releases the marker on a documented refusal or a queue receipt', async () => {
  const client = createQueryClient();
  let calls = 0;
  const set = vi.spyOn(Storage.prototype, 'setItem');
  server.use(
    http.post(base + first + '/orders', () => {
      calls++;
      if (calls === 1)
        return HttpResponse.json({ status: 'error', error: 'invalid order' }, { status: 422 });
      return queued('accepted-' + calls);
    }),
  );
  await expect(
    dispatchPaper(client, {
      ...order(),
      beforeSend: () => {
        throw new UnsentOperation('left');
      },
    }),
  ).rejects.toBeInstanceOf(UnsentOperation);
  expect(calls).toBe(0);
  expect(set).not.toHaveBeenCalled();
  await expect(dispatchPaper(client, order())).rejects.toMatchObject({ status: 422 });
  expect(sessionStorage.length).toBe(0);
  await expect(dispatchPaper(client, order())).resolves.toEqual({
    status: 'queued',
    id: 'accepted-2',
  });
  expect(sessionStorage.length).toBe(0);
  await expect(dispatchPaper(client, order())).resolves.toEqual({
    status: 'queued',
    id: 'accepted-3',
  });
  expect(calls).toBe(3);
});

it('keeps an uncertain result in the current document when session storage is disabled', async () => {
  const client = createQueryClient();
  let calls = 0;
  for (const method of ['getItem', 'setItem', 'removeItem'] as const) {
    vi.spyOn(Storage.prototype, method).mockImplementation(() => {
      throw Error('disabled');
    });
  }
  server.use(
    http.post(base + first + '/orders', () => {
      calls++;
      return HttpResponse.json({ status: 'error', error: 'not available' }, { status: 503 });
    }),
  );
  await expect(dispatchPaper(client, order())).rejects.toBeInstanceOf(MissingOperationReceipt);
  await expect(dispatchPaper(client, order())).rejects.toBeInstanceOf(UnsentOperation);
  expect(calls).toBe(1);
});
