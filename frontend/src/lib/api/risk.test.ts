import { fetchContextBackup } from './context';
import { MissingOperationReceipt } from './errors';
import { beginReview } from './control';
import { afterEach, beforeEach, expect, it } from 'vitest';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { controlHandlers } from '@/mocks/control';
import { setControlToken } from './http';
import {
  fetchRiskLimits,
  haltOrders,
  resumeOrders,
  reconcileOrders,
  updateRiskLimits,
} from './risk';
import { riskConfigSchema, riskStateSchema } from './schemas';

beforeEach(() => server.use(...controlHandlers()));
afterEach(() => setControlToken(''));

it('authenticates manual controls and resets only a reviewed latch', async () => {
  await expect(haltOrders()).rejects.toMatchObject({ status: 401 });
  setControlToken('test-tab');
  const before = await fetchRiskLimits();
  const stopped = await haltOrders();
  const limits = {
    ...before.limits,
    preTrade: {
      ...before.limits.preTrade,
      maxBalanceAge: '1m30s',
      orders: [
        {
          provider: 'Spot',
          symbol: 'BTC-USDT',
          maxQuantity: '0.00000000000000001',
          maxNotional: '',
        },
      ],
    },
  };
  const revision = await beginReview();
  const updated = await updateRiskLimits(limits, revision);
  expect(updated.limits).toEqual(limits);
  expect(updated.state.halted).toBe(true);
  expect(updated.state.revision).not.toBe(stopped.revision);
  await expect(updateRiskLimits(limits, revision)).rejects.toMatchObject({ status: 412 });
  const repeated = await haltOrders();
  const firstReview = await beginReview();
  await expect(resumeOrders(stopped.revision, firstReview)).rejects.toMatchObject({ status: 409 });
  expect((await fetchRiskLimits()).state.halted).toBe(true);
  await expect(resumeOrders(repeated.revision, firstReview)).rejects.toMatchObject({ status: 412 });
  expect((await fetchRiskLimits()).state.halted).toBe(true);
  expect((await resumeOrders(repeated.revision, await beginReview())).cause).toBe('active');
});
it('never accepts a partial policy or a contradictory gate', async () => {
  const { state, limits } = await fetchRiskLimits();
  expect(riskStateSchema.safeParse({ ...state, cause: 'manual' }).success).toBe(false);
  expect(riskStateSchema.safeParse({ ...state, unconfirmed: 1 }).success).toBe(false);
  for (const preTrade of [
    undefined,
    {},
    { ...limits.preTrade, maxSignalAge: '0s' },
    { ...limits.preTrade, maxPriceAge: '-5h' },
    { ...limits.preTrade, orders: null },
  ]) {
    expect(riskConfigSchema.safeParse({ ...limits, preTrade }).success).toBe(false);
  }
});
it('keeps unresolved orders visible and rejects ambiguous counts or target swaps', async () => {
  setControlToken('test-tab');
  const r = await reconcileOrders('spot', 'account-a');
  expect(r.unresolved).toBe(1);
  expect(r.orders[0].issue).toBe('lookup_unverified');
  for (const change of [{ provider: 'swapped' }, { unresolved: 0 }, { revision: 'account-b' }]) {
    server.use(
      http.post('http://127.0.0.1:8880/risk/reconcile', () =>
        HttpResponse.json({ ...r, ...change }),
      ),
    );
    await expect(reconcileOrders('spot', 'account-a')).rejects.toThrow();
  }
});

it('requires a new durable stop and a cleared latch, not just a 2xx or a blocked snapshot', async () => {
  setControlToken('test-tab');
  const { state: active } = await fetchRiskLimits();
  const base = { ...active, halted: true, revision: 'lock' };
  const present = { ...base, cause: 'manual' };
  let calls = 0;
  const serve = (kind: 'halt' | 'resume', body: unknown, status = 200) =>
    server.use(
      http.post('http://127.0.0.1:8880/risk/' + kind, () => {
        calls++;
        return HttpResponse.json(body as object, { status });
      }),
    );
  for (const cause of ['manual', 'automatic', 'interrupted']) {
    serve('halt', { ...base, cause });
    await expect(haltOrders()).resolves.toMatchObject({ cause });
  }
  for (const body of [
    { ...base, cause: 'cooldown', cooldownUntil: '2026-01-02T03:04:05Z', circuitBreakerOpen: true },
    { ...base, cause: 'projecting', reservations: 1, pendingProjections: 1 },
    { ...base, cause: 'unavailable' },
    active,
  ]) {
    serve('halt', body);
    const before = calls;
    await expect(haltOrders()).rejects.toBeInstanceOf(MissingOperationReceipt);
    expect(calls - before).toBe(1);
  }
  serve('halt', present, 202);
  await expect(haltOrders()).rejects.toBeInstanceOf(MissingOperationReceipt);
  for (const body of [
    present,
    { ...active, revision: 'lock' },
    { ...active, breachCount: 2 },
    { ...active, reservations: 1, pendingProjections: 1 },
  ]) {
    serve('resume', body);
    const before = calls;
    await expect(resumeOrders('lock', 'config')).rejects.toBeInstanceOf(MissingOperationReceipt);
    expect(calls - before).toBe(1);
  }
  serve('resume', active);
  await expect(resumeOrders('lock', 'config')).resolves.toEqual(active);
  serve('resume', { error: 'context_restore_unverified' }, 503);
  await expect(resumeOrders('lock', 'config')).rejects.toMatchObject({
    status: 503,
    payload: { error: 'context_restore_unverified' },
  });
  expect(riskStateSchema.safeParse({ ...base, cause: 'projecting' }).success).toBe(false);
  expect(
    riskStateSchema.safeParse({ ...active, reservations: 2, pendingProjections: 1 }).success,
  ).toBe(false);
});

it('does not confirm another halt with an unchanged latch, without delaying the stop for a read', async () => {
  setControlToken('test-tab');
  const stopped = await haltOrders();
  let posts = 0,
    reads = 0;
  server.use(
    http.get('http://127.0.0.1:8880/risk/limits', () => {
      reads++;
      return HttpResponse.error();
    }),
    http.post('http://127.0.0.1:8880/risk/halt', async ({ request }) => {
      posts++;
      expect(request.headers.has('X-Meltica-Revision')).toBe(false);
      expect(await request.json()).toEqual({ confirm: true });
      return HttpResponse.json(stopped);
    }),
  );
  await expect(haltOrders(stopped.revision)).rejects.toBeInstanceOf(MissingOperationReceipt);
  expect([posts, reads]).toEqual([1, 0]);
});

it('matches normalized limits without rounding amounts and refuses uncertain write receipts', async () => {
  setControlToken('test-tab');
  const snapshot = await fetchRiskLimits();
  const cfg = {
    ...snapshot.limits,
    maxPositionSize: '+1.0500e2',
    maxNotionalValue: '1.23e-400',
    allowedOrderTypes: ['Limit', 'limit', 'Market'],
    preTrade: {
      ...snapshot.limits.preTrade,
      maxBalanceAge: '90s',
      orders: [{ provider: 'Desk', symbol: 'x-usd', maxQuantity: '001.03e-18', maxNotional: '' }],
    },
    circuitBreaker: { ...snapshot.limits.circuitBreaker, cooldown: '1500ms' },
  };
  const actual = {
    ...cfg,
    maxPositionSize: '105',
    maxNotionalValue: '0.' + '0'.repeat(399) + '123',
    allowedOrderTypes: ['Limit', 'Market'],
    preTrade: {
      ...cfg.preTrade,
      maxBalanceAge: '1m30s',
      orders: [
        { ...cfg.preTrade.orders[0], symbol: 'X-USD', maxQuantity: '0.00000000000000000103' },
      ],
    },
    circuitBreaker: { ...cfg.circuitBreaker, cooldown: '1.5s' },
  };
  let status = 200,
    received = actual,
    calls = 0;
  server.use(
    http.put('http://127.0.0.1:8880/risk/limits', () => {
      calls++;
      return HttpResponse.json({ ...snapshot, status: 'updated', limits: received }, { status });
    }),
  );
  await expect(updateRiskLimits(cfg, 'read')).resolves.toMatchObject({ limits: actual });
  for (const change of [
    { maxNotionalValue: '1.24e-400' },
    { preTrade: { ...actual.preTrade, maxBalanceAge: '1m30s1ns' } },
    {
      preTrade: {
        ...actual.preTrade,
        orders: [{ ...actual.preTrade.orders[0], provider: 'desk' }],
      },
    },
    {
      preTrade: {
        ...actual.preTrade,
        orders: [{ ...actual.preTrade.orders[0], maxQuantity: '1.04e-18' }],
      },
    },
    { circuitBreaker: { ...actual.circuitBreaker, threshold: 200 } },
    { allowedOrderTypes: [] },
    { orderBurst: 2 },
  ]) {
    const before = calls;
    received = { ...actual, ...change };
    await expect(updateRiskLimits(cfg, 'read')).rejects.toBeInstanceOf(MissingOperationReceipt);
    expect(calls - before).toBe(1);
  }
  received = actual;
  status = 202;
  await expect(updateRiskLimits(cfg, 'read')).rejects.toBeInstanceOf(MissingOperationReceipt);
});

it('does not silently repair malformed numbers in snapshots and positive receipts', async () => {
  setControlToken('test-tab');
  const snap = await fetchRiskLimits();
  const config = { ...snap.limits, priceBandPercent: 1 };
  const lossy = (value: object) =>
    new HttpResponse(
      JSON.stringify(value).replace(
        '"priceBandPercent":1,',
        '"priceBandPercent":1.00000000000000001,',
      ),
      { headers: { 'Content-Type': 'application/json' } },
    );
  const root = 'http://127.0.0.1:8880';
  server.use(
    http.get(root + '/risk/limits', () => lossy({ ...snap, limits: config })),
    http.put(root + '/risk/limits', () => lossy({ ...snap, limits: config, status: 'updated' })),
    http.get(root + '/context/backup', () => lossy({ providers: [], lambdas: [], risk: config })),
  );
  await expect(fetchRiskLimits()).rejects.toThrow('cannot be represented safely');
  await expect(fetchContextBackup()).rejects.toThrow('cannot be represented safely');
  await expect(updateRiskLimits(config, 'last')).rejects.toBeInstanceOf(MissingOperationReceipt);
  for (const key of ['priceBandPercent', 'orderThrottle']) {
    expect(riskConfigSchema.safeParse({ ...config, [key]: 1e16 }).success).toBe(false);
    expect(riskConfigSchema.safeParse({ ...config, [key]: Number.MAX_SAFE_INTEGER }).success).toBe(
      true,
    );
  }
});

it('makes the offline controls reject an underflow before application or version changes', async () => {
  setControlToken('test-tab');
  const original = await fetchRiskLimits();
  const revision = await beginReview();
  const raw = JSON.stringify({ ...original.limits, priceBandPercent: 1 }).replace(
    '"priceBandPercent":1,',
    '"priceBandPercent":1e-400,',
  );
  expect(raw).toContain('1e-400');
  const response = await fetch('http://127.0.0.1:8880/risk/limits', {
    method: 'PUT',
    body: raw,
    headers: {
      'Content-Type': 'application/json',
      Authorization: 'Bearer test-tab',
      'X-Meltica-Revision': revision,
    },
  });
  expect(response.status).toBe(400);
  expect(await fetchRiskLimits()).toEqual(original);
  expect(await beginReview()).toBe(revision);
});
