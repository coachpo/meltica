import type { MarketInstrument, SimulationParameters } from '@/lib/types';
import type { Values } from '@/lib/configuration';
export function defaults(item: MarketInstrument): SimulationParameters {
  return {
    cash: item.contractType === 'inverse' ? '1' : '10000',
    base: '0',
    makerBps: '1',
    takerBps: '2',
    halfSpreadBps: '1',
    slippageBps: '1',
    participationPct: '20',
    dataLatencyMs: 100,
    orderLatencyMs: 100,
    maxAgeMs: 10000,
    leverage: 1,
    maintenanceBps: item.model === 'future' ? '40' : '0',
    settlementBps: '0',
  };
}

export function decimal(raw: string, positive = false) {
  const v = raw.trim();
  return (
    /^\d+(?:\.\d{1,36})?$/.test(v) &&
    v.replace('.', '').replace(/^0+/, '').length <= 50 &&
    (!positive || /[1-9]/.test(v))
  );
}

// The engine compares rates before rounding. A basis point one input
// unit below a boundary must not be rounded up by binary64 validation.
const fullScale = BigInt('1' + '0'.repeat(36));
const rateCeiling = BigInt(10000) * fullScale;
function scaled(text: string) {
  const [whole, fraction = ''] = text.trim().split('.');
  return BigInt(whole + fraction.padEnd(36, '0'));
}

function integer(raw: string, lo: number, hi: number) {
  return (
    /^-?\d+$/.test(raw.trim()) &&
    Number(raw) >= lo &&
    Number(raw) <= hi &&
    Number.isSafeInteger(Number(raw))
  );
}

export function parseScenario(item: MarketInstrument, edits: Values) {
  const original = defaults(item);
  const raw = {
    ...Object.fromEntries(Object.entries(original).map(([k, v]) => [k, String(v)])),
    seed: '7',
    ...edits,
  } as Record<keyof SimulationParameters | 'seed', string>;
  const errors: Values = {};
  const feeKeys = [
    'makerBps',
    'takerBps',
    'slippageBps',
    'halfSpreadBps',
    'maintenanceBps',
    'settlementBps',
  ] as const;
  for (const field of feeKeys) {
    if (!decimal(raw[field]) || scaled(raw[field]) >= rateCeiling)
      errors[field] = 'Enter 0 to less than 10,000 bps.';
  }
  if (
    !errors.halfSpreadBps &&
    !errors.slippageBps &&
    scaled(raw.halfSpreadBps) + scaled(raw.slippageBps) >= rateCeiling
  )
    errors.slippageBps = 'Half spread plus slippage must be below 10,000 bps.';
  if (!decimal(raw.cash, true)) errors.cash = 'Enter a positive amount.';
  if (!decimal(raw.base)) errors.base = 'Enter a nonnegative amount.';
  if (
    !decimal(raw.participationPct, true) ||
    scaled(raw.participationPct) > BigInt(100) * fullScale
  )
    errors.participationPct = 'Enter a percentage above 0 and at most 100.';
  for (const name of ['dataLatencyMs', 'orderLatencyMs'] as const)
    if (!integer(raw[name], 0, 86400000)) errors[name] = 'Use 0–86,400,000 whole milliseconds.';
  if (!integer(raw.seed, -2147483648, 2147483647)) errors.seed = 'Use a signed 32-bit integer.';
  if (!integer(raw.maxAgeMs, 1, Number.MAX_SAFE_INTEGER))
    errors.maxAgeMs = 'Use a positive number of whole milliseconds.';
  if (!integer(raw.leverage, 1, 100)) errors.leverage = 'Enter an integer from 1 to 100.';
  if (
    item.model === 'future' &&
    (!decimal(raw.maintenanceBps, true) ||
      (!errors.leverage && scaled(raw.maintenanceBps) * BigInt(raw.leverage) >= rateCeiling))
  )
    errors.maintenanceBps = 'Maintenance must be positive and below the initial margin rate.';
  const parameters: SimulationParameters = {
    cash: raw.cash.trim(),
    base: raw.base.trim(),
    makerBps: raw.makerBps.trim(),
    takerBps: raw.takerBps.trim(),
    halfSpreadBps: raw.halfSpreadBps.trim(),
    slippageBps: raw.slippageBps.trim(),
    participationPct: raw.participationPct.trim(),
    maintenanceBps: raw.maintenanceBps.trim(),
    settlementBps: raw.settlementBps.trim(),
    dataLatencyMs: Number(raw.dataLatencyMs),
    orderLatencyMs: Number(raw.orderLatencyMs),
    maxAgeMs: Number(raw.maxAgeMs),
    leverage: Number(raw.leverage),
  };
  return { raw, errors, parameters, seed: Number(raw.seed) };
}
