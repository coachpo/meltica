import { reviewedStrategyName } from '@/lib/instance-definition';
import type { ContextStatus, InstanceActionResponse, RestoreRejected } from '@/lib/types';
import {
  aliasSchema,
  gitOriginSchema,
  impactSchema,
  installed,
  selectionSchema,
} from './source-schemas';
import { checkedRecord } from '@/lib/checked-record';
import { validAlias } from '@/lib/strategy-selector';
import { validDuration } from '@/lib/duration';
import { z } from 'zod';
import { redactSettings } from '@/lib/settings';

export const contextStatusSchema = z
  .object({
    contextState: z.enum(['ready', 'restore_unverified', 'change_unverified']),
    uncertainProviders: z.array(z.string().min(1)).optional(),
    uncertainInstances: z.array(z.string().min(1)).optional(),
  })
  .refine(
    (row) =>
      (row.contextState === 'change_unverified') ===
      !!(row.uncertainInstances?.length || row.uncertainProviders?.length),
  ) satisfies z.ZodType<ContextStatus>;

export const errorPayloadSchema = z.object({
  error: z.string(),
  status: z.string().optional(),
  message: z.string().optional(),
  details: checkedRecord(z.string(), z.unknown()).optional(),
  diagnostics: z
    .array(
      z.object({
        stage: z.enum(['compile', 'execute', 'validation']),
        message: z.string(),
        hint: z.string().optional(),
        line: z.int().optional(),
        column: z.int().optional(),
      }),
    )
    .optional(),
});

const strategyConfigSchema = z.object({
  name: z.string(),
  type: z.string(),
  description: z.string().optional(),
  default: z.unknown().optional(),
  required: z.boolean(),
});

export const strategySchema = z
  .object({
    name: z.string(),
    displayName: z.string(),
    description: z.string().optional(),
    tag: z.string().optional(),
    config: z.array(strategyConfigSchema),
    events: z.array(z.string()),
  })
  .passthrough();

export const strategyListSchema = z.object({
  strategies: z.array(strategySchema),
});

const pinDigest = selectionSchema.shape.hash;

const strategyModuleRevisionSchema = z
  .object({
    ...installed,
    hash: pinDigest,
    tag: z.string().optional(),
    path: z.string(),
    size: z.number(),
    retired: z.boolean().optional(),
    alias: z.string().optional(),
  })
  .passthrough();

const strategyModuleResolutionSchema = z.object({
  ...installed,
  name: z.string(),
  hash: z.string(),
  tag: z.string(),
  alias: z.string().optional(),
  file: z.string(),
  path: z.string(),
});

export const strategyModuleSummarySchema = z
  .object({
    sourceRestricted: z.boolean(),
    ...installed,
    name: z.string(),
    file: z.string(),
    path: z.string(),
    selectedRevisionHash: pinDigest,
    latestReplacementHash: pinDigest.optional(),
    selectedRevisionTag: z.string(),
    tags: z.array(z.string()),
    tagAliases: checkedRecord(z.string(), pinDigest),
    revisions: z.array(strategyModuleRevisionSchema),
    size: z.number(),
    metadata: strategySchema,
  })
  .passthrough()
  .refine(
    (m) =>
      // The list endpoint can return a single revision under a hash filter.
      m.revisions.length < 2 ||
      (!!m.latestReplacementHash &&
        m.latestReplacementHash !== m.tagAliases.latest &&
        m.revisions.some((r) => r.hash === m.latestReplacementHash)),
    'Invalid replacement for latest',
  );

export const strategyModulesResponseSchema = z.object({
  modules: z.array(strategyModuleSummarySchema),
  total: z.int().nonnegative(),
  offset: z.int().nonnegative(),
  limit: z.int().nonnegative().optional(),
});

export const strategyModuleOperationResponseSchema = z
  .object({
    status: z.enum(['validated', 'pending_refresh']),
    module: strategyModuleResolutionSchema,
    review: z
      .object({
        key: z.string().min(1),
        latestHash: z.string(),
        tagHash: z.string(),
        aliases: z.array(aliasSchema),
        affected: z.array(impactSchema),
      })
      .optional(),
  })
  .refine((data) => (data.status === 'validated') === !!data.review);

const tagReceipt = z.strictObject({
  strategy: z.string().min(1),
  tag: z.string().min(1),
  hash: z.string().min(1),
});
export const strategyTagMutationResponseSchema = z.discriminatedUnion('status', [
  tagReceipt.extend({
    status: z.literal('tag_assigned'),
    previousHash: z.string(),
    refresh: z.boolean(),
  }),
  tagReceipt.extend({ status: z.literal('tag_deleted'), allowOrphan: z.boolean() }),
]);

const resourceName = z
  .string()
  .trim()
  .min(1)
  .refine(
    (name) => name !== '.' && name !== '..' && !name.includes('/'),
    'Use a single resource name without slashes.',
  );

const lambdaStrategySpecSchema = z.strictObject({
  contract: z.int().positive().max(2147483647).optional(),
  identifier: z.string().trim().min(1),
  config: checkedRecord(z.string(), z.unknown()).refine(
    (config) => config.dry_run === undefined || typeof config.dry_run === 'boolean',
    'dry_run must be true or false',
  ),
  selector: z.string().optional(),
  tag: z.string().optional(),
  hash: z.string().optional(),
});

const providerSymbolsSchema = z.strictObject({
  symbols: z
    .array(z.string().trim().min(1).toUpperCase())
    .min(1)
    .transform((rows) => [...new Set(rows)]),
});

const instanceLinksSchema = z.object({
  self: z.string().optional(),
  usage: z.string().optional(),
});

const moduleRevisionUsageSchema = z
  .object({
    strategy: z.string(),
    hash: z.string(),
    instances: z.array(z.string()),
    count: z.number(),
    firstSeen: z.string().optional(),
    lastSeen: z.string().optional(),
    running: z.boolean(),
  })
  .passthrough();

export const instanceSummarySchema = z
  .object({
    id: z.string(),
    strategyIdentifier: z.string(),
    dryRun: z.boolean(),
    baseline: z.boolean(),
    strategyTag: z.string().optional(),
    strategyHash: z.string(),
    strategySelector: z.string(),
    providers: z.array(z.string()),
    aggregatedSymbols: z.array(z.string()),
    running: z.boolean(),
    pendingStop: z.boolean(),
    openOrders: z.int().nonnegative(),
    originId: z.uuid(),
    usage: moduleRevisionUsageSchema.optional(),
    links: instanceLinksSchema,
  })
  .passthrough();

export const instanceSpecSchema = z.strictObject({
  id: resourceName,
  strategy: lambdaStrategySpecSchema,
  scope: checkedRecord(
    z
      .string()
      .min(1)
      .refine((name) => name === name.trim(), 'Remove whitespace around provider names'),
    providerSymbolsSchema,
  ).refine((scope) => Object.keys(scope).length > 0, 'Assign at least one provider'),
});

function sameEntries(values: string[], expected: Set<string>) {
  return values.length === expected.size && values.every((v) => expected.delete(v));
}

export const instanceSnapshotResponseSchema = instanceSpecSchema
  .extend({
    id: z
      .string()
      .refine((id) => id === id.trim())
      .pipe(resourceName),
    strategy: lambdaStrategySpecSchema.extend({
      contract: z.int().positive().max(2147483647),
      selector: z.string().min(1),
      hash: pinDigest,
      config: checkedRecord(z.string(), z.unknown()).pipe(
        z.object({ dry_run: z.boolean() }).catchall(z.unknown()),
      ),
    }),

    baseline: z.boolean(),
    providers: z.array(z.string()),
    aggregatedSymbols: z.array(z.string()),
    running: z.boolean(),
    pendingStop: z.boolean(),
    openOrders: z.int().nonnegative(),
    originId: z.uuid(),
    usage: moduleRevisionUsageSchema.optional(),
    links: instanceLinksSchema,
  })
  .refine((row) => {
    const strategy = row.strategy;
    if ((row.running && row.pendingStop) || reviewedStrategyName(strategy) !== strategy.identifier)
      return false;
    if (
      strategy.selector.includes('@') &&
      strategy.selector !== strategy.identifier + '@' + strategy.hash
    )
      return false;
    return (
      sameEntries(row.providers, new Set(Object.keys(row.scope))) &&
      sameEntries(
        row.aggregatedSymbols,
        new Set(Object.values(row.scope).flatMap((entry) => entry.symbols)),
      )
    );
  });

export const instanceActionResponseSchema = z.strictObject({
  id: z.string().min(1),
  status: z.literal('ok'),
  action: z.enum(['start', 'stop']),
}) satisfies z.ZodType<InstanceActionResponse>;

export const strategyModuleUsageResponseSchema = z.object({
  selector: z.string(),
  strategy: z.string(),
  hash: z.string(),
  usage: moduleRevisionUsageSchema,
  instances: z.array(instanceSummarySchema),
  total: z.number(),
  offset: z.number(),
  limit: z.int().nonnegative().nullable().optional(),
});

export const strategyRegistryExportSchema = z
  .object({
    registryRevision: z.string().min(1),
    registry: checkedRecord(
      z.string(),
      z.object({
        owner: gitOriginSchema.optional(),
        tags: checkedRecord(z.string(), z.string()),
        hashes: checkedRecord(
          z.string(),
          z.object({
            ...installed,
            tag: z.string(),
            path: z.string(),
          }),
        ),
      }),
    ),
    usage: z.array(moduleRevisionUsageSchema),
  })
  .refine(({ registry }) =>
    Object.entries(registry).every(
      ([name, entry]) =>
        Object.keys(entry.tags).every((tag) => validAlias(name, tag)) &&
        Object.values(entry.hashes).every((h) => validAlias(name, h.tag)),
    ),
  );

const instrumentSchema = z.object({
  symbol: z.string(),
  type: z.string(),
  baseCurrency: z.string(),
  quoteCurrency: z.string(),
  venue: z.string(),
  expiry: z.string().optional(),
  contractValue: z.number().optional(),
  contractCurrency: z.string().optional(),
  strike: z.number().optional(),
  optionType: z.string().optional(),
  priceIncrement: z.string().optional(),
  quantityIncrement: z.string().optional(),
  pricePrecision: z.int().optional(),
  quantityPrecision: z.int().optional(),
  notionalPrecision: z.int().optional(),
  minNotional: z.string().optional(),
  minQuantity: z.string().optional(),
  maxQuantity: z.string().optional(),
});

const settingsSchema = z.object({
  description: z.string().optional(),
  name: z.string(),
  type: z.string(),
  default: z.unknown().optional(),
  required: z.boolean(),
});

export const adapterMetadataSchema = z.object({
  identifier: z.string(),
  displayName: z.string(),
  venue: z.string(),
  description: z.string().optional(),
  capabilities: z.array(z.string()),
  settingsSchema: z.array(settingsSchema),
});

export const providerStatusSchema = z.enum(['pending', 'starting', 'running', 'stopped', 'failed']);

const providerRuntime = z
  .strictObject({
    name: z.string().min(1),
    identifier: z.string().min(1),
    baseline: z.boolean(),
    credentialsConfigured: z.boolean(),
    executionReady: z.boolean(),
    revision: z.string().min(1),
    pendingStop: z.boolean(),
    instrumentCount: z.int().nonnegative(),
    instrumentRevision: z.uuid().optional(),
    settings: checkedRecord(z.string(), z.unknown()).transform(redactSettings),
    running: z.boolean(),
    status: providerStatusSchema,
    startupError: z.string().optional(),
    dependentInstances: z.array(z.string().min(1)).default([]),
    dependentInstanceCount: z.int().nonnegative().default(0),
  })
  .refine(
    (row) =>
      (row.instrumentCount === 0 || !!row.instrumentRevision) &&
      row.running === (row.status === 'running') &&
      (!row.pendingStop || row.status === 'stopped') &&
      (!row.executionReady || row.running) &&
      (!row.startupError || row.status === 'failed') &&
      row.dependentInstanceCount === row.dependentInstances.length &&
      new Set(row.dependentInstances).size === row.dependentInstanceCount,
  );

export const providerSchema = providerRuntime
  .safeExtend({
    adapter: z.string(),
  })
  .refine((row) => row.identifier === row.adapter && (row.running || row.instrumentCount === 0));

export const providerDetailSchema = providerRuntime
  .safeExtend({
    instruments: z.array(instrumentSchema),
    adapter: adapterMetadataSchema,
  })
  .refine(
    (row) =>
      row.identifier === row.adapter.identifier && row.instrumentCount === row.instruments.length,
  );

export const providersResponseSchema = z.object({
  providers: z
    .array(providerSchema)
    .refine((rows) => new Set(rows.map((p) => p.name)).size === rows.length),
});

export const adaptersResponseSchema = z.object({
  adapters: z.array(adapterMetadataSchema),
});

export const instancesResponseSchema = z.object({
  instances: z.array(instanceSummarySchema),
});

export const orderRecordSchema = z.object({
  originId: z.uuid().optional(),
  retiredAt: z.int().optional(),
  strategy: z.string().optional(),
  strategyHash: z.string().optional(),
  id: z.string(),
  provider: z.string(),
  strategyInstance: z.string(),
  clientOrderId: z.string(),
  symbol: z.string(),
  side: z.string(),
  type: z.string(),
  quantity: z.string(),
  price: z.string().optional(),
  state: z.string(),
  externalReference: z.string().optional(),
  placedAt: z.number().int(),
  metadata: checkedRecord(z.string(), z.unknown()).optional(),
  acknowledgedAt: z.number().int().optional(),
  completedAt: z.number().int().optional(),
  createdAt: z.number().int(),
  updatedAt: z.number().int(),
});

export const executionRecordSchema = z.object({
  originId: z.uuid().optional(),
  orderId: z.string(),
  provider: z.string(),
  strategyInstance: z.string(),
  executionId: z.string(),
  quantity: z.string(),
  price: z.string(),
  fee: z.string().optional(),
  feeAsset: z.string().optional(),
  liquidity: z.string().optional(),
  tradedAt: z.number().int(),
  metadata: checkedRecord(z.string(), z.unknown()).optional(),
  createdAt: z.number().int(),
});

const balanceRecordSchema = z.object({
  provider: z.string(),
  asset: z.string(),
  total: z.string(),
  available: z.string(),
  snapshotAt: z.number().int(),
  metadata: checkedRecord(z.string(), z.unknown()).optional(),
  createdAt: z.number().int(),
  updatedAt: z.number().int(),
});

const historyCount = z.int().min(0).max(500);

export const orderHistoryResponseSchema = z.object({
  orders: z.array(orderRecordSchema),
  count: historyCount,
});

export const executionHistoryResponseSchema = z.object({
  executions: z.array(executionRecordSchema),
  count: historyCount,
});

export const balanceHistoryResponseSchema = z.object({
  balances: z.array(balanceRecordSchema),
  count: historyCount,
});

const positiveDecimal = z
  .string()
  .trim()
  .refine(
    (s) =>
      /^\+?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/.test(s) && /[1-9]/.test(s.split(/[eE]/)[0]),
    'Enter a positive decimal number.',
  );

const cooldown = z
  .string()
  .trim()
  .refine((value) => !value || validDuration(value), 'Enter a duration such as 30s or 1m30s.');
const optionalDuration = cooldown.refine(
  (value) => !value || validDuration(value, true),
  'Enter a positive duration or leave it empty.',
);
const optionalMaximum = z.union([z.literal(''), positiveDecimal]);
const perOrderLimit = z
  .strictObject({
    provider: resourceName,
    symbol: z.string().trim().min(1).toUpperCase(),
    maxQuantity: optionalMaximum,
    maxNotional: optionalMaximum,
  })
  .refine((value) => !!value.maxQuantity || !!value.maxNotional, {
    path: ['maxQuantity'],
    message: 'Enter a quantity or a notional cap.',
  });

export const preTradeSchema = z.strictObject({
  maxSignalAge: optionalDuration,
  maxPriceAge: optionalDuration,
  maxThrottleWait: optionalDuration,
  maxBalanceAge: optionalDuration,
  orders: z.array(perOrderLimit).superRefine((rows, ctx) => {
    const seen = new Set<string>();
    rows.forEach(({ provider, symbol }, index) => {
      const id = JSON.stringify([provider, symbol]);
      if (seen.has(id))
        ctx.addIssue({
          code: 'custom',
          path: [index, 'symbol'],
          message: 'Use each provider and symbol pair only once.',
        });
      seen.add(id);
    });
  }),
});

export const riskConfigSchema = z.strictObject({
  preTrade: preTradeSchema,
  maxPositionSize: positiveDecimal,
  maxNotionalValue: positiveDecimal,
  notionalCurrency: z.string().trim().min(1),
  orderThrottle: z.number().positive().max(Number.MAX_SAFE_INTEGER),
  orderBurst: z.int().positive(),
  maxConcurrentOrders: z.int().nonnegative(),
  priceBandPercent: z.number().nonnegative().max(Number.MAX_SAFE_INTEGER),
  allowedOrderTypes: z.array(z.string().trim().min(1)),
  killSwitchEnabled: z.boolean(),
  maxRiskBreaches: z.int().nonnegative(),
  circuitBreaker: z
    .strictObject({
      enabled: z.boolean(),
      threshold: z.int().nonnegative(),
      cooldown,
    })
    .superRefine((value, ctx) => {
      if (!value.enabled) return;
      if (!value.threshold) {
        ctx.addIssue({
          code: 'custom',
          path: ['threshold'],
          message: 'Enter a positive breaker threshold.',
        });
      }
      if (!validDuration(value.cooldown, true)) {
        ctx.addIssue({ code: 'custom', path: ['cooldown'], message: 'Enter a positive cooldown.' });
      }
    }),
});

export const riskStateSchema = z
  .object({
    halted: z.boolean(),
    breachCount: z.int().nonnegative(),
    circuitBreakerOpen: z.boolean(),
    cooldownUntil: z.iso.datetime({ offset: true }).optional(),
    cause: z.enum([
      'active',
      'manual',
      'automatic',
      'interrupted',
      'cooldown',
      'unavailable',
      'projecting',
    ]),
    revision: z.string().min(1),
    reservations: z.int().nonnegative(),
    unconfirmed: z.int().nonnegative(),
    pendingProjections: z.int().nonnegative(),
    lastDenial: z
      .object({
        originId: z.uuid(),
        at: z.int().positive(),
        instance: z.string(),
        provider: z.string(),
        symbol: z.string(),
        reason: z.string(),
        category: z.string(),
      })
      .optional(),
  })
  .refine(
    (r) =>
      r.halted === (r.cause !== 'active') &&
      r.circuitBreakerOpen === (r.cause === 'cooldown') &&
      !!r.cooldownUntil === r.circuitBreakerOpen &&
      r.unconfirmed <= r.reservations &&
      r.pendingProjections <= r.reservations &&
      (r.cause !== 'projecting' || r.pendingProjections > 0) &&
      ((r.cause !== 'active' && r.cause !== 'cooldown') || r.pendingProjections === 0),
  );
export const riskSnapshotSchema = z.object({
  limits: riskConfigSchema,
  state: riskStateSchema,
  manualControl: z.boolean(),
});

export const reconciliationSchema = z
  .object({
    provider: z.string().min(1),
    revision: z.string().min(1),
    checked: z.int().positive(),
    unresolved: z.int().nonnegative(),
    orders: z.array(
      z.object({
        provider: z.string(),
        clientOrderId: z.string().min(1),
        symbol: z.string(),
        state: z.string(),
        issue: z
          .enum(['account_unverified', 'lookup_unverified', 'projection_unverified'])
          .optional(),
      }),
    ),
  })
  .refine((r) => r.unresolved === r.orders.filter((o) => o.issue).length);

export const riskUpdateResponseSchema = riskSnapshotSchema.extend({ status: z.literal('updated') });

const providerBackupSchema = z.strictObject({
  name: resourceName.refine((name) => name !== '__proto__', 'This name is reserved.'),
  adapter: z.string().trim().min(1).toLowerCase(),
  config: checkedRecord(z.string(), z.unknown()).transform(redactSettings),
});

// Compare one code point at a time: whole-word lowercasing changes
// Greek final sigma, and full uppercasing can expand one letter to two.
// The gateway checks the same simple-fold rule before any mutation.
function resourceKey(name: string) {
  return Array.from(name, (char) => {
    if (char.charCodeAt(0) < 128) return char.toUpperCase();
    const lower = char.toLowerCase();
    const upper = lower.toUpperCase();
    if (upper === char) return char;
    const equivalent = new RegExp('^\\u{' + char.codePointAt(0)!.toString(16) + '}$', 'iu');
    return equivalent.test(upper) ? upper : equivalent.test(lower) ? lower : char;
  }).join('');
}

export const contextBackupSchema = z
  .strictObject({
    providers: z.array(providerBackupSchema),
    lambdas: z.array(
      instanceSpecSchema.transform((spec) => ({
        ...spec,
        strategy: { ...spec.strategy, config: redactSettings(spec.strategy.config) },
      })),
    ),
    risk: checkedRecord(z.string(), z.unknown()).transform(redactSettings).pipe(riskConfigSchema),
  })
  .superRefine(({ providers, lambdas }, ctx) => {
    for (const [section, ids] of [
      ['providers', providers.map((provider) => provider.name)],
      ['lambdas', lambdas.map((instance) => instance.id)],
    ] as const) {
      if (new Set(ids.map(resourceKey)).size !== ids.length) {
        ctx.addIssue({ code: 'custom', path: [section], message: 'Duplicate resource name.' });
      }
    }
  });

export const restoreRejectedSchema = z.strictObject({
  status: z.literal('error'),
  error: z.enum(['context_not_applied', 'context_resume_failed']),
  message: z.string().trim().min(1),
}) satisfies z.ZodType<RestoreRejected>;

export const restoreContextResponseSchema = z.strictObject({
  status: z.literal('restored'),
});

export const cleanupReceiptSchema = z.object({
  status: z.literal('error'),
  error: z.literal('revision_cleanup_incomplete'),
  message: z.string().min(1),
  details: z.strictObject({
    selector: z.string().min(1),
    remainingHashes: z
      .array(pinDigest)
      .min(1)
      .refine((rows) => rows.every((hash, i) => i === 0 || rows[i - 1] < hash)),
  }),
});
export const strategyRefreshResponseSchema = z.object({
  status: z.enum(['refreshed', 'partial_refresh']),
  results: z.array(
    z.discriminatedUnion('reason', [
      z.strictObject({
        selector: z.string().min(1),
        strategy: z.string().min(1),
        hash: pinDigest,
        previousHash: pinDigest,
        instances: z.array(z.string().min(1)).length(1),
        reason: z.enum(['refreshed', 'alreadyPinned', 'retired']),
      }),
      z.strictObject({ selector: z.string().min(1), reason: z.literal('unmatched') }),
    ]),
  ),
});

export const refreshEffectsSchema = z.strictObject({
  context: contextStatusSchema.optional(),
  tagAssigned: z.boolean(),
  results: strategyRefreshResponseSchema.shape.results,
  issues: z
    .array(
      z.strictObject({
        instance: z.string().min(1),
        selector: z.string().min(1),
        previousHash: pinDigest,
        stage: z.enum(['resolve', 'configuration', 'stop', 'replace']),
        setting: z.string().min(1).optional(),
      }),
    )
    .min(1),
});
