import type {
  MarketInstrument,
  MarketSpan,
  MarketSummary,
  MarketWindow,
  MarketSeries,
} from '@/lib/types';
import type { Presentation } from './locale';

export const venues = {
  okx: ['SPOT', 'MARGIN', 'SWAP', 'FUTURES', 'OPTION', 'EVENTS'],
  binance: ['SPOT', 'UM', 'CM', 'OPTION'],
} as const;
export const categories = [
  'spot',
  'margin',
  'perpetual',
  'future',
  'option',
  'event',
  'xperp',
] as const;
export function feedPhase(state: string, ui: Presentation) {
  return state === 'listening' ? ui.t('Connected · waiting for trades') : ui.label(state);
}

export const venueName = (venue: string) =>
  venue === 'okx' ? 'OKX' : venue === 'binance' ? 'Binance' : venue;
export const minute = 60_000;
export const isBar = (feed: string) => feed === '1m' || feed === 'mark1m';
export const isStream = (feed: string) => feed === 'trades' || feed === 'aggTrades';
export const isSignal = (feed: string) => isStream(feed) || feed === '1m';
export const activeListing = (item: MarketInstrument, now: number) =>
  item.listed &&
  (item.state === 'live' || item.state === 'TRADING') &&
  (item.listedAt ?? 0) <= now &&
  (item.continuousAt ?? 0) <= now &&
  (!item.expires || now < item.expires);
export const priceUnit = (item: MarketInstrument) =>
  item.category === 'option' && item.venue === 'okx' ? item.settle : item.quote;
export const walletUnit = (item: MarketInstrument) =>
  item.model === 'spot' ? item.quote : item.settle;
export function contractUnit(t: Presentation['t'], quantity?: string) {
  if (quantity == null) return t('Contracts');
  return t(/^[+-]?0*1(?:\.0+)?$/.test(quantity) ? 'contract' : 'contracts');
}

export function sizeUnit(item: MarketInstrument, ui: Presentation, quantity?: string) {
  if (
    ['spot', 'margin'].includes(item.category) ||
    (item.venue === 'binance' && item.segment === 'UM')
  )
    return item.base;
  return contractUnit(ui.t, quantity);
}

export function marketHref(key: string) {
  return '/markets?' + new URLSearchParams({ instrument: key });
}
export function archiveHref(series?: Partial<MarketWindow>) {
  const search = new URLSearchParams();
  if (series?.key) search.set('key', series.key);
  if (series?.feed) search.set('feed', series.feed);
  if (series?.from && series?.to) {
    search.set('from', String(series.from));
    search.set('to', String(series.to));
  }
  return '/markets/archive' + (search.size ? '?' + search : '');
}
export function simulationHref(
  mode: 'paper' | 'backtest',
  selection: Pick<MarketWindow, 'key'> & Partial<MarketWindow>,
  strategy?: string | null,
) {
  const search = new URLSearchParams({ mode, key: selection.key });
  if (strategy) search.set('strategy', strategy);
  if (selection.feed) search.set('feed', selection.feed);
  if (mode === 'backtest' && selection.from && selection.to) {
    search.set('from', String(selection.from));
    search.set('to', String(selection.to));
  }
  return '/lab?' + search;
}
export function runHref(id: string) {
  return '/lab?' + new URLSearchParams({ run: id });
}

export type Period = { from: string; to: string };
export function asUTC(ms: number) {
  return new Date(ms)
    .toISOString()
    .slice(0, -1)
    .replace(/\.000$/, '')
    .replace(/T(\d\d:\d\d):00$/, 'T$1');
}
export const asPeriod = ({ from, to }: MarketSpan): Period => ({
  from: asUTC(from),
  to: asUTC(to),
});
// A partially entered date or clock cannot mean midnight, local time,
// or a missing optional expiry.
export function readUTC(value: string) {
  const [day, clock] = value.split('T');
  if (!day || !clock) return Number.NaN;
  return Date.parse(value + 'Z');
}

export function validUTC(ms: number) {
  return Number.isSafeInteger(ms) && ms > 0 && ms <= 253402300799999;
}

export function readPeriod(
  draft: Period,
  feed?: string,
): { span?: MarketSpan; errors: Record<string, string> } {
  const from = readUTC(draft.from),
    to = readUTC(draft.to);
  const errors: Record<string, string> = {};
  for (const [name, ms] of [
    ['from', from],
    ['to', to],
  ] as const) {
    if (!validUTC(ms)) errors[name] = 'Enter a valid UTC time.';
    else if (feed && isBar(feed) && ms % minute) errors[name] = 'Choose a whole UTC minute.';
  }
  if (to <= from) errors.to = 'End must follow start.';
  return Object.keys(errors).length ? { errors } : { errors, span: { from, to } };
}

export function selectedRange(params: Pick<URLSearchParams, 'get'>) {
  const from = Number(params.get('from')),
    to = Number(params.get('to'));
  if (!validUTC(from) || !validUTC(to) || to <= from) return;
  return { from, to };
}
export const seriesRange = (row: MarketSummary): MarketWindow => ({
  key: row.key,
  feed: row.feed,
  from: row.first,
  to: row.last + (isBar(row.feed) ? minute : 1),
});

export function recentRange(hours: number, now: number, expiry?: number) {
  const end = Math.floor(Math.min(now, expiry || now) / minute) * minute;
  return { from: end - hours * 60 * minute, to: end };
}

// Mirror the causal reference windows loaded by the simulator. A trade
// uses the *previous completed* mark minute, never a later bar's close.
export function references(item: MarketInstrument, window: MarketWindow): MarketWindow[] {
  const { from, to, feed, key } = window;
  if (item.key !== key || !isSignal(feed)) return [];
  const result: MarketWindow[] = [];
  if (item.model === 'future') {
    const bar = feed === '1m';
    const first = Math.floor(from / minute) * minute - (bar ? 0 : minute);
    const end = Math.floor((to - (bar ? 0 : 1)) / minute) * minute;
    result.push({ key, feed: 'mark1m', from: first, to: end });
    // The final minute trades at its closing boundary, after any funding
    // assessment there. Individual trades still stop strictly before to.
    if (item.feeds.includes('funding'))
      result.push({ key, feed: 'funding', from, to: bar ? to + 1 : to });
  }
  if (item.feeds.includes('delivery') && to === item.expires)
    result.push({ key, feed: 'delivery', from: to, to: to + 1 });
  return result;
}
export const sameSeries = (a: MarketSeries, b: MarketSeries) =>
  a.key === b.key && a.feed === b.feed;

export function feedName(feed: string, ui: Presentation) {
  switch (feed) {
    case '1m':
      return ui.t('1 min bars');
    case 'mark1m':
      return ui.t('1 min marks');
    case 'trades':
      return ui.t('Trades');
    case 'aggTrades':
      return ui.t('Aggregate trades');
    case 'funding':
      return ui.t('Funding rates');
    case 'delivery':
      return ui.t('Settlement price');
    default:
      return feed;
  }
}

// A funding series contains rates. A wallet event at that same instant
// is a transfer of settlement currency, not another percentage.
export function simulationEventName(kind: string, ui: Presentation) {
  switch (kind) {
    case 'funding':
      return ui.t('Funding settlement');
    case 'delivery':
      return ui.t('Contract delivery');
    case 'exercise':
      return ui.t('Option exercise');
    case 'expired_otm':
      return ui.t('No exercise value');
    case 'expired_flat':
      return ui.t('No position at expiry');
    default:
      return ui.label(kind);
  }
}
