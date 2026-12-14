import { it, expect } from 'vitest';
import { presentation } from './locale';
import type { MarketInstrument } from '@/lib/types';
import {
  asPeriod,
  sizeUnit,
  readPeriod,
  activeListing,
  seriesRange,
  references,
  archiveHref,
  selectedRange,
} from './markets';

const market: MarketInstrument = {
  key: 'okx:FUTURES:A',
  state: 'live',
  venue: 'okx',
  segment: 'FUTURES',
  nativeId: 'A',
  listed: true,
  category: 'future',
  model: 'future',
  feeds: ['trades', '1m', 'mark1m', 'delivery'],
  expires: 240000,
  observedAt: 100,
};
it('maps the end of stored history to an exclusive interval without rounding tied trades', () => {
  const bar = seriesRange({ key: market.key, first: 60000, last: 120000, count: 2, feed: '1m' });
  expect(bar.to).toBe(180000);
  const fill = seriesRange({
    key: market.key,
    first: 60033,
    last: 60033,
    count: 3,
    feed: 'trades',
  });
  expect(readPeriod(asPeriod(fill), 'trades').span).toEqual({ from: 60033, to: 60034 });
  expect(readPeriod(asPeriod(fill), '1m').span).toBeUndefined();
  expect(new URL(archiveHref(fill), 'https://test.invalid').searchParams.get('key')).toEqual(
    market.key,
  );
  expect(selectedRange(new URLSearchParams('from=3&to=Infinity'))).toBeUndefined();
});
it('uses only completed reference minutes and the expiration instant of this exact contract', () => {
  const range = { key: market.key, feed: 'trades', from: 120003, to: 240000 };
  expect(activeListing(market, 239999)).toBe(true);
  expect(activeListing(market, 240000)).toBe(false);
  expect(references(market, range)).toEqual([
    { ...range, feed: 'mark1m', from: 60000, to: 180000 },
    { ...range, feed: 'delivery', from: 240000, to: 240001 },
  ]);
  expect(references(market, { ...range, key: 'another' })).toEqual([]);
  expect(
    references(
      { ...market, feeds: ['1m', 'mark1m', 'funding'] },
      { ...range, feed: '1m', from: 120000, to: 180000 },
    ).map((x) => [x.feed, x.from, x.to]),
  ).toEqual([
    ['mark1m', 120000, 180000],
    ['funding', 120000, 180001],
  ]);
});

it('includes the funding instant used by the final close, but not a trade beyond the range', () => {
  const contract = {
    ...market,
    venue: 'okx',
    segment: 'SWAP',
    category: 'perpetual',
    key: 'okx:SWAP:X-Y',
    feeds: ['1m', 'trades', 'mark1m', 'funding'],
  };
  const to = 8 * 3600 * 1000;
  for (const feed of ['trades', '1m']) {
    const window = { key: contract.key, feed, from: to - 180000, to };
    expect(references(contract, window).find((s) => s.feed === 'funding')).toEqual({
      ...window,
      feed: 'funding',
      to: feed === '1m' ? to + 1 : to,
    });
  }
});

it('requires both UTC parts and preserves the exact millisecond at a time boundary', () => {
  const start = '2026-12-12T20:00';
  const end = '2026-12-12T20:00:00.001';
  for (const value of ['T20:00', '2026-12-12T', ''])
    expect(readPeriod({ from: value, to: end }).errors.from).toBe('Enter a valid UTC time.');
  expect(readPeriod({ from: start, to: end }).span).toEqual({
    from: 1797105600000,
    to: 1797105600001,
  });
  expect(readPeriod({ from: start, to: end }, '1m').errors.to).toBe('Choose a whole UTC minute.');
});

it('inflects exact contract quantities but preserves the unit of a spot instrument', () => {
  const ui = presentation('en');
  expect(sizeUnit(market, ui)).toBe('Contracts');
  expect(sizeUnit(market, ui, '-1.000')).toBe('contract');
  expect(sizeUnit(market, ui, '1.000000000000000001')).toBe('contracts');
  expect(sizeUnit(market, presentation('zh-CN'), '1')).toBe('张');
  expect(sizeUnit({ ...market, category: 'spot', base: 'BTC' }, ui, '1')).toBe('BTC');
});
