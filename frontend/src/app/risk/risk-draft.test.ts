import { describe, expect, it } from 'vitest';
import { riskDraft, parseLimits, mergeOrderTypes } from './risk-draft';
import { limitChanges } from '@/lib/limits';

const base = {
  preTrade: {
    maxSignalAge: '',
    maxPriceAge: '',
    maxThrottleWait: '',
    maxBalanceAge: '',
    orders: [],
  },
  maxPositionSize: '10.0000000000000001',
  maxNotionalValue: '1000',
  notionalCurrency: 'USD',
  orderThrottle: 0.5,
  orderBurst: 1,
  maxConcurrentOrders: 0,
  priceBandPercent: 0,
  allowedOrderTypes: ['Limit'],
  killSwitchEnabled: false,
  maxRiskBreaches: 0,
  circuitBreaker: { enabled: false, threshold: 0, cooldown: '' },
};

describe('reviewing risk limits', () => {
  it('distinguishes empty, zero, false and optional cooldown', () => {
    const draft = riskDraft(base);
    expect(parseLimits(draft, '').limits).toEqual(base);
    expect(parseLimits({ ...draft, enabled: true }, '').errors).toMatchObject({
      threshold: expect.any(String),
      cooldown: expect.any(String),
    });
    for (const key of [
      'maxPositionSize',
      'maxConcurrentOrders',
      'priceBandPercent',
      'maxRiskBreaches',
      'threshold',
    ]) {
      expect(parseLimits({ ...draft, [key]: '' }, '').errors[key]).toBeDefined();
    }
  });
  it('applies pending order types in the review and keeps exact financial strings', () => {
    expect(mergeOrderTypes(['Market'], ' MARKET , limit , Limit, Stop')).toEqual([
      'Market',
      'limit',
      'Stop',
    ]);
    const { limits } = parseLimits(riskDraft(base), 'limit, Market');
    expect(limits?.maxPositionSize).toBe(base.maxPositionSize);
    expect(limitChanges(base, limits!)).toEqual([
      { title: 'Allowed order types', from: 'Limit', to: 'Limit, Market' },
    ]);
  });
});

it('does not present a literal allowlist entry as unrestricted access', () => {
  const changes = limitChanges(
    { ...base, allowedOrderTypes: [] },
    { ...base, allowedOrderTypes: ['All types'] },
  );
  expect(changes).toEqual([{ title: 'Allowed order types', from: 'All types', to: '"All types"' }]);
});

it('reviews cap edits in native units and never merges different aliases', () => {
  const draft = riskDraft(base);
  const cap = {
    provider: 'Desk',
    symbol: 'x-usd',
    maxQuantity: '0.000000000000000001',
    maxNotional: '',
  };
  const proposal = {
    ...draft,
    maxThrottleWait: '1m30s',
    orders: [cap, { ...cap, provider: 'desk', maxNotional: '3' }],
  };
  const next = parseLimits(proposal, '');
  expect(next.errors).toEqual({});
  expect(next.limits?.preTrade.orders[0]).toEqual({ ...cap, symbol: 'X-USD' });
  const changes = limitChanges(base, next.limits!);
  expect(changes).toHaveLength(4);
  expect(changes[1]).toEqual({
    title: 'Quantity cap · Desk / X-USD',
    from: 'Not set',
    to: cap.maxQuantity,
  });
  expect(
    parseLimits({ ...draft, orders: [cap, { ...cap, symbol: 'X-USD' }] }, '').errors[
      'orders.1.symbol'
    ],
  ).toMatch(/only once/);
  expect(
    parseLimits({ ...draft, orders: [{ ...cap, maxQuantity: '' }] }, '').errors[
      'orders.0.maxQuantity'
    ],
  ).toMatch(/cap/);
  expect(parseLimits({ ...draft, maxBalanceAge: '0s' }, '').limits).toBeUndefined();
});

it('refuses inputs that would silently disable or alter an order limit', () => {
  const draft = riskDraft(base);
  for (const [field, input] of [
    ['maxRiskBreaches', '1e-400'],
    ['maxConcurrentOrders', '1.00000000000000001'],
    ['threshold', '0.99999999999999999'],
    ['orderBurst', '5.000000000000000001'],
    ['priceBandPercent', '1e-400'],
    ['orderThrottle', '12.345678901234567891'],
  ]) {
    const r = parseLimits({ ...draft, [field]: input }, '');
    expect(r.limits, field).toBeUndefined();
    expect(r.errors[field]).toContain('precision');
  }
  const { limits, errors } = parseLimits(
    {
      ...draft,
      maxPositionSize: '1.23e-400',
      maxRiskBreaches: '+0.0',
      threshold: '1e2',
      orderThrottle: '.125',
      priceBandPercent: '1.230000e-19',
    },
    '',
  );
  expect(errors).toEqual({});
  expect(limits).toMatchObject({
    maxPositionSize: '1.23e-400',
    maxRiskBreaches: 0,
    orderThrottle: 0.125,
    priceBandPercent: 1.23e-19,
    circuitBreaker: { threshold: 100 },
  });
});
