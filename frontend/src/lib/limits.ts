import type { Presentation } from './locale';
import type { RiskConfig } from './types';

export const riskGroups = [
  {
    title: 'Market exposure',
    description:
      'Totals are per symbol across providers, in native quote units without conversion. Market orders reserve the higher of the reference and observed execution estimate.',
    fields: [
      ['maxPositionSize', 'Max position size', 'Absolute units per symbol'],
      ['maxNotionalValue', 'Max notional value', 'Quantity × price'],
      ['notionalCurrency', 'Notional currency', 'Label only'],
      ['priceBandPercent', 'Price band (%)', 'Limit orders only. 0 disables this band.'],
    ],
  },
  {
    title: 'Order submission',
    description: 'The rate and burst limits apply to the gateway and each provider–symbol pair.',
    fields: [
      ['orderThrottle', 'Orders per second', 'Positive rate'],
      ['orderBurst', 'Burst capacity', 'Orders per burst'],
      ['maxConcurrentOrders', 'Concurrent orders', 'Per symbol; 0 means no cap'],
      ['allowedOrderTypes', 'Allowed order types', 'An empty list permits all types'],
    ],
  },
  {
    title: 'Age and wait limits',
    description:
      'Leave a duration empty to disable that time limit. Missing required data still blocks live orders.',
    fields: [
      ['maxSignalAge', 'Signal age', 'Since the triggering event, including queued time'],
      ['maxPriceAge', 'Price age', 'Reference and venue observations'],
      ['maxBalanceAge', 'Balance age', 'Since the account balance check started'],
      ['maxThrottleWait', 'Throttle wait', 'Combined global and symbol wait'],
    ],
  },
  {
    title: 'Automatic stops',
    description:
      'The kill switch can also halt orders immediately after a fill breaches exposure limits.',
    fields: [
      ['killSwitchEnabled', 'Kill switch', 'Halt on a qualifying breach'],
      ['maxRiskBreaches', 'Kill threshold', '0 disables the count trigger'],
      ['enabled', 'Circuit breaker', 'Pause orders until cooldown ends'],
      ['threshold', 'Breaker threshold', 'Breaches before a pause'],
      ['cooldown', 'Cooldown', 'Duration such as 30s or 1m30s'],
    ],
  },
] as const;

export type LimitKey = (typeof riskGroups)[number]['fields'][number][0];

export const durationKey = (key: LimitKey) =>
  key === 'cooldown' ||
  key === 'maxSignalAge' ||
  key === 'maxPriceAge' ||
  key === 'maxBalanceAge' ||
  key === 'maxThrottleWait';
export function flattenRisk({ circuitBreaker, preTrade, ...other }: RiskConfig) {
  return { ...other, ...circuitBreaker, ...preTrade };
}

export function riskValue(
  key: LimitKey,
  value: string | number | boolean | string[],
  ui?: Presentation,
) {
  const label = ui?.label ?? ((text: string) => text);
  if (typeof value === 'boolean') return label(value ? 'Enabled' : 'Disabled');
  if (Array.isArray(value)) {
    if (!value.length) return label('All types');
    return value
      .map((type) => (/^[a-z0-9_-]+$/i.test(type) ? type : JSON.stringify(type)))
      .join(', ');
  }
  if (value === '') return label('Not set');
  if (value === 0 && key === 'maxConcurrentOrders') return label('0 (no cap)');
  if (value === 0 && (key === 'maxRiskBreaches' || key === 'priceBandPercent'))
    return label('0 (off)');
  return ui && key !== 'notionalCurrency' && !durationKey(key) ? ui.amount(value) : String(value);
}

export function limitChanges(base: RiskConfig, draft: RiskConfig, ui?: Presentation) {
  const before = flattenRisk(base),
    next = flattenRisk(draft);
  const changes: { title: string; from: string; to: string }[] = riskGroups.flatMap((group) =>
    group.fields.flatMap(([key, title]) =>
      JSON.stringify(before[key]) === JSON.stringify(next[key])
        ? []
        : [{ title, from: riskValue(key, before[key], ui), to: riskValue(key, next[key], ui) }],
    ),
  );

  const index = (data: RiskConfig) =>
    new Map(data.preTrade.orders.map((row) => [JSON.stringify([row.provider, row.symbol]), row]));
  const a = index(base),
    b = index(draft);
  for (const key of new Set([...a.keys(), ...b.keys()])) {
    const current = a.get(key),
      target = b.get(key);
    const { provider, symbol } = target ?? current!;
    for (const [field, title] of [
      ['maxQuantity', 'Quantity cap'],
      ['maxNotional', 'Notional cap'],
    ] as const) {
      const from = current?.[field] ?? '',
        to = target?.[field] ?? '';
      if (from === to) continue;
      const name = ui?.label(title) ?? title;
      const display = (v: string) =>
        v ? (ui?.amount(v) ?? v) : (ui?.label('Not set') ?? 'Not set');
      changes.push({
        title: name + ' · ' + provider + ' / ' + symbol,
        from: display(from),
        to: display(to),
      });
    }
  }
  return changes;
}
