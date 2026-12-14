import { describe, expect, it } from 'vitest';
import { contextBackupSchema, riskConfigSchema, strategyModuleSummarySchema } from './schemas';

const riskConfig = {
  preTrade: {
    maxSignalAge: '',
    maxPriceAge: '',
    maxThrottleWait: '',
    maxBalanceAge: '',
    orders: [],
  },
  maxPositionSize: '1',
  maxNotionalValue: '100',
  notionalCurrency: 'USD',
  orderThrottle: 0.5,
  orderBurst: 1,
  maxConcurrentOrders: 0,
  priceBandPercent: 0,
  allowedOrderTypes: [],
  killSwitchEnabled: false,
  maxRiskBreaches: 0,
  circuitBreaker: {
    enabled: false,
    threshold: 0,
    cooldown: '0s',
  },
};

describe('contextBackupSchema', () => {
  it.each(['lambdas', 'providers'] as const)('rejects a missing or null %s', (field) => {
    const valid = { providers: [], lambdas: [], risk: riskConfig };
    expect(contextBackupSchema.parse(valid)).toEqual(valid);
    for (const value of [null, undefined, {}, false]) {
      expect(contextBackupSchema.safeParse({ ...valid, [field]: value }).success).toBe(false);
    }
  });

  it('does not coerce values that change safeguard behavior', () => {
    for (const patch of [
      { killSwitchEnabled: 'false' },
      { maxPositionSize: '0' },
      { maxNotionalValue: '0x10' },
      { orderBurst: 1.1 },
      { orderThrottle: 0 },
      { priceBandPercent: -1 },
      { maxRiskBreaches: undefined },
      { maxConcurrentOrders: null },
      { circuitBreaker: { enabled: true, threshold: 1, cooldown: '0s' } },
      { circuitBreaker: { enabled: true, threshold: 0, cooldown: '1m' } },
    ]) {
      expect(riskConfigSchema.safeParse({ ...riskConfig, ...patch }).success).toBe(false);
    }
  });
});

describe('strategyModuleSummarySchema', () => {
  const source = { origin: { kind: 'local' }, contract: 1 };
  const hash = 'sha256:' + '3'.repeat(64);
  const baseModule = {
    sourceRestricted: false,
    ...source,
    name: 'logging',
    file: 'logging.js',
    path: 'strategies/logging.js',
    selectedRevisionHash: hash,
    selectedRevisionTag: '1.0.0',
    tags: ['stable'],
    tagAliases: { stable: hash },
    revisions: [{ ...source, path: 'logging/' + hash.slice(7) + '/logging.js', hash, size: 1 }],
    size: 1,
    metadata: {
      name: 'logging',
      displayName: 'Logging',
      description: 'desc',
      config: [],
      events: [],
    },
  };

  it('requires selected revision metadata', () => {
    const parsed = strategyModuleSummarySchema.parse(baseModule);

    expect(parsed.selectedRevisionHash).toEqual(hash);
    expect(parsed.selectedRevisionTag).toEqual('1.0.0');
  });

  it('rejects an incomplete digest in the selected version, alias or a revision', () => {
    const short = hash.slice(0, -1);
    for (const patch of [
      { selectedRevisionHash: short },
      { tagAliases: { stable: short } },
      { revisions: [{ ...baseModule.revisions[0], hash: short }] },
    ]) {
      expect(strategyModuleSummarySchema.safeParse({ ...baseModule, ...patch }).success).toBe(
        false,
      );
    }
  });

  it('requires a contract and origin for each installed revision', () => {
    for (const invalid of [
      { contract: 0 },
      { origin: undefined },
      { origin: { kind: 'git', name: 'missing identity' } },
    ]) {
      expect(strategyModuleSummarySchema.safeParse({ ...baseModule, ...invalid }).success).toBe(
        false,
      );
      expect(
        strategyModuleSummarySchema.safeParse({
          ...baseModule,
          revisions: [{ ...baseModule.revisions[0], ...invalid }],
        }).success,
      ).toBe(false);
    }
  });

  it('rejects summaries without a tag list', () => {
    expect(() =>
      strategyModuleSummarySchema.parse({
        ...baseModule,
        tags: undefined,
      }),
    ).toThrow('Invalid input: expected array, received undefined');
  });
});
