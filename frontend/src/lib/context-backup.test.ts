import { describe, expect, it } from 'vitest';

import {
  formatContextBackupPayload,
  getSensitiveKeyFragments,
  sanitizeContextBackupPayload,
} from './context-backup';

const baseRiskConfig = {
  preTrade: {
    maxSignalAge: '',
    maxPriceAge: '',
    maxThrottleWait: '',
    maxBalanceAge: '',
    orders: [],
  },
  maxPositionSize: '250',
  maxNotionalValue: '5000',
  notionalCurrency: 'USD',
  orderThrottle: 5,
  orderBurst: 10,
  maxConcurrentOrders: 15,
  priceBandPercent: 2,
  allowedOrderTypes: ['limit', 'market'],
  killSwitchEnabled: true,
  maxRiskBreaches: 3,
  circuitBreaker: {
    enabled: true,
    threshold: 2,
    cooldown: '5m',
  },
};

describe('sanitizeContextBackupPayload', () => {
  it('removes sensitive keys recursively without mutating input', () => {
    const payload = {
      providers: [
        {
          name: 'alpha',
          adapter: 'binance',
          config: {
            api_key: 'should-be-removed',
            secret: 'also-removed',
            nested: {
              token: 'remove-me',
              keep: 'ok',
              samples: [{ 'private-key': 'remove-me', depth: 100 }, [], null],
            },
          },
        },
      ],
      lambdas: [
        {
          id: 'lambda-1',
          scope: { alpha: { symbols: ['ETH-USDT'] } },
          strategy: {
            identifier: 'grid',
            config: {
              secret_token: 'strip',
              ttl: 1,
            },
          },
        },
      ],
      risk: {
        ...baseRiskConfig,
        passphrase: 'remove',
        apiKey: 'remove',
      },
    } satisfies Record<string, unknown>;

    const clone = structuredClone(payload);
    const sanitized = sanitizeContextBackupPayload(payload);

    expect(payload).toEqual(clone);

    expect(sanitized.providers).toHaveLength(1);
    const providerConfig = sanitized.providers[0].config;
    expect(providerConfig.api_key).toBeUndefined();
    expect(providerConfig.secret).toBeUndefined();
    expect((providerConfig.nested as Record<string, unknown>).token).toBeUndefined();
    expect(providerConfig.nested).toEqual({ keep: 'ok', samples: [{ depth: 100 }, [], null] });
    expect(formatContextBackupPayload(payload)).not.toMatch(
      /remove-me|should-be-removed|also-removed|strip/,
    );

    const lambdaConfig = (sanitized.lambdas[0].strategy as Record<string, unknown>)
      .config as Record<string, unknown>;
    expect(lambdaConfig.secret_token).toBeUndefined();
    expect(lambdaConfig.ttl).toBe(1);

    expect(sanitized.risk.maxPositionSize).toBe('250');
    expect((sanitized.risk as Record<string, unknown>).passphrase).toBeUndefined();
  });

  it('distinguishes an explicit empty replacement from a partial file', () => {
    expect(() => sanitizeContextBackupPayload({})).toThrow(/risk/i);
    expect(() => sanitizeContextBackupPayload({ risk: baseRiskConfig })).toThrow(/providers/i);
    expect(() =>
      sanitizeContextBackupPayload({ providers: [], lambdas: null, risk: baseRiskConfig }),
    ).toThrow(/lambdas/i);
    const sanitized = sanitizeContextBackupPayload({
      risk: baseRiskConfig,
      providers: [],
      lambdas: [],
    });
    expect(sanitized).toEqual({ risk: baseRiskConfig, providers: [], lambdas: [] });
  });

  it('keeps provider names even if they contain sensitive key fragments', () => {
    const input = {
      providers: [{ name: 'token-pair', adapter: 'okx', config: {} }],
      lambdas: [
        {
          id: 'alpha',
          strategy: { identifier: 'noop', config: {} },
          scope: { 'token-pair': { symbols: ['ETH-USDT'] } },
        },
      ],
      risk: baseRiskConfig,
    };
    expect(sanitizeContextBackupPayload(input)).toEqual(input);
    expect(() =>
      sanitizeContextBackupPayload({
        ...input,
        providers: input.providers.concat(input.providers),
      }),
    ).toThrow(/Duplicate/);
  });
});

describe('getSensitiveKeyFragments', () => {
  it('includes documented fragments', () => {
    const fragments = getSensitiveKeyFragments();
    expect(fragments).toEqual(expect.arrayContaining(['api_key', 'secret', 'token']));
  });
});

it('previews the same single-code-point name collisions as the gateway', () => {
  const validate = (ids: string[]) =>
    sanitizeContextBackupPayload({
      risk: baseRiskConfig,
      lambdas: [],
      providers: ids.map((name) => ({ name, adapter: 'okx', config: {} })),
    });
  for (const ids of [
    ['A', 'a'],
    ['Σ', 'ς'],
    ['DeskΣ', 'Deskς'],
    ['K', 'K'],
    ['ẞ', 'ß'],
  ])
    expect(() => validate(ids)).toThrow(/Duplicate/);
  expect(validate(['ı', 'i', 'İ', 'SS', 'ß']).providers).toHaveLength(5);
});

it('reviews the normalized adapter while preserving the original connection name', () => {
  const snapshot = sanitizeContextBackupPayload({
    providers: [{ name: 'Named-Desk', adapter: ' OKX ', config: {} }],
    lambdas: [],
    risk: baseRiskConfig,
  });
  expect(snapshot.providers).toEqual([{ name: 'Named-Desk', adapter: 'okx', config: {} }]);
});
