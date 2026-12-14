import { fitsWireNumber, lostPrecision } from '@/lib/numeric';
import { riskConfigSchema } from '@/lib/api/schemas';
import { flattenRisk, type LimitKey } from '@/lib/limits';
import type { RiskConfig } from '@/lib/types';

export type Draft = Record<
  Exclude<LimitKey, 'enabled' | 'killSwitchEnabled' | 'allowedOrderTypes'>,
  string
> & {
  enabled: boolean;
  killSwitchEnabled: boolean;
  allowedOrderTypes: string[];
  orders: RiskConfig['preTrade']['orders'];
};

export function riskDraft(limits: RiskConfig): Draft {
  const item = flattenRisk(limits);
  return {
    ...item,
    orderThrottle: String(item.orderThrottle),
    orderBurst: String(item.orderBurst),
    maxRiskBreaches: String(item.maxRiskBreaches),
    priceBandPercent: String(item.priceBandPercent),
    maxConcurrentOrders: String(item.maxConcurrentOrders),
    threshold: String(item.threshold),
  };
}

export function mergeOrderTypes(existing: string[], incoming: string) {
  const values = [...existing];
  for (const item of incoming.split(/[,\n]/)) {
    const value = item.trim();
    if (value && !values.some((other) => other.toLowerCase() === value.toLowerCase()))
      values.push(value);
  }
  return values;
}

const numericText = /^[+]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/;

export function parseLimits(draft: Draft, orderType: string) {
  const {
    enabled,
    threshold,
    cooldown,
    maxSignalAge,
    maxPriceAge,
    maxBalanceAge,
    maxThrottleWait,
    orders,
    ...rest
  } = draft;
  const errors: Record<string, string> = {};
  function numeric(field: LimitKey, raw: string) {
    const text = raw.trim();
    if (!numericText.test(text)) return NaN;
    if (fitsWireNumber(text)) return Number(text);
    errors[field] = lostPrecision;
    return NaN;
  }
  const parsed = riskConfigSchema.safeParse({
    ...rest,
    preTrade: { maxSignalAge, maxPriceAge, maxBalanceAge, maxThrottleWait, orders },
    orderThrottle: numeric('orderThrottle', rest.orderThrottle),
    orderBurst: numeric('orderBurst', rest.orderBurst),
    maxRiskBreaches: numeric('maxRiskBreaches', rest.maxRiskBreaches),
    maxConcurrentOrders: numeric('maxConcurrentOrders', rest.maxConcurrentOrders),
    priceBandPercent: numeric('priceBandPercent', rest.priceBandPercent),
    allowedOrderTypes: mergeOrderTypes(rest.allowedOrderTypes, orderType),
    circuitBreaker: { enabled, threshold: numeric('threshold', threshold), cooldown },
  });
  if (!parsed.success) {
    for (const issue of parsed.error.issues) {
      const field = String(issue.path.at(-1)) as LimitKey;
      if (issue.path[1] === 'orders') {
        const key = issue.path.slice(1).join('.');
        const amount = field as string;
        if (
          issue.message === 'Use each provider and symbol pair only once.' ||
          issue.message === 'Enter a quantity or a notional cap.'
        )
          errors[key] = issue.message;
        else
          errors[key] =
            amount === 'maxQuantity' || amount === 'maxNotional'
              ? 'Enter a positive number or leave it empty.'
              : 'This value is required.';
        continue;
      }
      if (errors[field]) continue;
      const raw = draft[field];
      if (typeof raw === 'string' && !raw.trim()) errors[field] = 'This value is required.';
      else if (field === 'orderThrottle') errors[field] = 'Enter a rate greater than 0.';
      else if (field === 'priceBandPercent') errors[field] = 'Enter a percentage of 0 or greater.';
      else if (field === 'orderBurst' || (field === 'threshold' && enabled))
        errors[field] = 'Enter a whole number greater than 0.';
      else if (
        field === 'threshold' ||
        field === 'maxConcurrentOrders' ||
        field === 'maxRiskBreaches'
      )
        errors[field] = 'Enter a whole number of 0 or greater.';
      else errors[field] = issue.message;
    }
  }
  return { limits: parsed.data, errors };
}
