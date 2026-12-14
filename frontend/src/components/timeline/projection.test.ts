import { describe, it, expect } from 'vitest';
import type { SimulationFill } from '@/lib/types';
import {
  clip,
  nearest,
  project,
  reduce,
  stepFill,
  timeDomain,
  track,
  viewport,
  type Point,
} from './projection';

function point(time: number, value?: number): Point {
  return {
    kind: 'market',
    time,
    sequence: String(time),
    price: value?.toString(),
    drawdownPct: value?.toString(),
  };
}
const fill: SimulationFill = {
  orderId: 'local',
  time: 2000,
  sequence: '9007199254740993',
  id: 'f',
  side: 'BUY',
  price: '23',
  quantity: '1',
  liquidity: 'maker',
  fee: '0',
  feeAsset: 'USD',
};
describe('event projection', () => {
  it('keeps gaps and missing values as breaks, not zeros, even in one pixel', () => {
    const p = [
      point(1, 1),
      point(2, 2),
      point(3, 3),
      point(6, 0),
      point(7),
      point(8, 4),
      point(50, 2),
    ];
    const data = track(p, [{ from: 4, to: 6 }], [], 'archive');
    const range = clip(0, 7, p.length);
    const scale = viewport(p, range, 1);
    const series = reduce(data, range, scale, 'price');
    expect(series.min).toBe(BigInt(0));
    expect(series.vertices.filter((v) => v.move).map((v) => v.index)).toEqual([0, 3, 5]);
    expect(series.vertices.some((v) => v.index === 4)).toBe(false);
    expect(project(data, range, scale, 'price', 120, true)!.line.match(/M/g)).toHaveLength(3);
    expect(project(data, range, scale, 'volume', 120, false)).toBeUndefined();
  });
  it('draws the last accepted paper print but never joins it to an isolated settlement', () => {
    const points = [
      { ...point(100, 4), sequence: '41', equity: '10' },
      { ...point(110, 3), sequence: '42', equity: '9' },
      { time: 400, kind: 'settlement', sequence: '400', equity: '11' },
    ];
    const gaps = [{ from: 110, to: 400 }];
    const paper = track(points, gaps, [], 'paper');
    const range = clip(0, points.length, points.length);
    const scale = viewport(points, range, 300);
    expect([...paper.breaks]).toEqual([0, 0, 1]);
    expect([...track(points, gaps, [], 'archive').breaks]).toEqual([0, 1, 1]);
    expect([...track(points, gaps, [], 'backtest').breaks]).toEqual([0, 1, 1]);
    const equity = project(paper, range, scale, 'equity', 100, false)!;
    expect(equity.line).toBe('M0,50L10,94M300,6');
    expect(equity.dots).toBe('M300,6h0');
    expect(project(paper, range, scale, 'price', 100, false)?.line).toBe('M0,6L10,94');
    expect(project(paper, range, scale, 'price', 100, false)?.dots).toBe('');
    const tied = [points[0], points[1], { ...points[1], sequence: '44' }, points[2]];
    expect([...track(tied, gaps, [], 'paper').breaks]).toEqual([0, 0, 1, 1]);
  });
  it('uses time and exact sequence for multiple fills, preserving execution prices and source order', () => {
    const p = [
      point(1000, 10),
      { ...point(2000, 14), kind: 'mark', sequence: fill.sequence },
      { ...point(2000, 15), sequence: '9007199254740992' },
      { ...point(2000, 16), sequence: fill.sequence },
      { ...point(8000, 13), sequence: fill.sequence },
    ];
    const data = track(
      p,
      [],
      [
        fill,
        { ...fill, side: 'SELL', id: 'g', price: '8' },
        { ...fill, id: 'missing', sequence: '44' },
      ],
      'backtest',
    );
    expect(data.markers.map((m) => m.index)).toEqual([3, 3]);
    expect(data.byIndex.get(3)?.map((f) => f.id)).toEqual(['f', 'g']);
    expect(data.unplaced).toBe(1);
    const d = clip(0, 10, p.length);
    const scale = viewport(p, d, 700);
    const quote = project(data, d, scale, 'price', 100, true)!;
    expect(quote.top).toBe('23');
    expect(quote.bottom).toBe('8');
    expect(quote.buys).toMatch(/^M100,6l/);
    expect(quote.sells).toMatch(/^M100,94l/);
    expect(nearest(p, d, 7600)).toEqual(4);
    expect(nearest(p, d, 1900)).toEqual(1);
    expect(clip(-2, 3, p.length)).toEqual({ start: 0, end: 2 });
    expect(clip(10, 3, p.length)).toEqual({ start: 2, end: 4 });
  });
  it.each([
    {
      middle: '1000000000000000000',
      low: '999999999999999999',
      high: '1000000000000000001',
      delta: '2',
    },
    {
      middle: '-0.123456789012345678901232',
      low: '-0.123456789012345678901233',
      high: '-0.123456789012345678901231',
      delta: '0.000000000000000000000002',
    },
  ])('retains both extrema within one pixel near $middle', ({ middle, low, high, delta }) => {
    const points = [middle, high, low, low, middle].map((equity, i) => ({
      ...point(10),
      sequence: String(i),
      equity,
    }));
    const range = clip(0, points.length, points.length);
    const scale = viewport(points, range, 1);
    const data = track(points, [], [], 'backtest');
    const series = reduce(data, range, scale, 'equity');
    expect(series.vertices.map((v) => v.index)).toEqual([0, 1, 2, 4]);
    expect(project(data, range, scale, 'equity', 100, false)).toMatchObject({
      top: high,
      bottom: low,
      delta,
      line: 'M0.5,50L0.5,6L0.5,94L0.5,50',
    });
  });
  it('retains the actual extreme drawdown and event markers on long intervals', () => {
    const n = 100000;
    const p = Array.from({ length: n }, (_, i) => point(i, i === 45678 ? 98 : i === 45679 ? 0 : 8));
    const fills = Array.from({ length: 2000 }, (_, i) => ({
      ...fill,
      id: String(i),
      time: i * 50,
      sequence: String(i * 50),
    }));
    const data = track(p, [], fills, 'backtest'),
      d = clip(0, n, n),
      scale = viewport(p, d, 320);
    const series = reduce(data, d, scale, 'drawdownPct');
    expect(series.vertices.length).toBeLessThanOrEqual(321 * 4);
    expect(
      series.vertices.filter((v) => [BigInt(0), BigInt(98)].includes(v.value)).map((v) => v.index),
    ).toEqual([45678, 45679]);
    expect(project(data, d, scale, 'drawdownPct', 90, false)?.bottom).toBe('98');
    expect(project(data, d, scale, 'price', 90, true)?.buys.match(/M/g)).toHaveLength(2000);
  });
});

it('does not flatten small changes in a large equity balance or price', () => {
  const points = ['10000000000000000', '10000000000000001', '10000000000000000.5'].map(
    (equity, k) => ({ ...point(k + 10), equity }),
  );
  const d = clip(0, 3, 3);
  const trace = project(
    track(points, [], [], 'backtest'),
    d,
    viewport(points, d, 100),
    'equity',
    100,
    false,
  )!;
  expect(trace.line).toBe('M0,94L50,6L100,50');
  expect(trace.delta).toBe('1');
  expect(trace.top).toBe('10000000000000001');
  expect(trace.bottom).toBe('10000000000000000');
});

it('steps through each fill on the same print before advancing to a later event', () => {
  const markers = [
    { index: 2, fill },
    { index: 2, fill: { ...fill, id: 'second' } },
    { index: 5, fill: { ...fill, id: 'third' } },
  ];
  expect(stepFill(markers, 1, 1)?.fill.id).toBe('f');
  expect(stepFill(markers, 2, 1, 'f')?.fill.id).toBe('second');
  expect(stepFill(markers, 2, -1, 'second')?.fill.id).toBe('f');
  expect(stepFill(markers, 2, 1, 'second')?.fill.id).toBe('third');
  expect(stepFill(markers, 2, -1, 'f')?.fill.id).toBe('third');
  expect(stepFill(markers, 5, 1, 'third')?.fill.id).toBe('f');
  expect(stepFill(markers, 4, -1)?.fill.id).toBe('second');
  expect(stepFill([], 0, 1)).toBeUndefined();
});

it('selects all simultaneous events with inclusive start and exclusive end, without inventing edge values', () => {
  const list = [
    point(1000, 1),
    point(1500, 2),
    { ...point(1500, 3), kind: 'funding' },
    point(1500, 4),
    point(3400, 5),
  ];
  expect(timeDomain(list, { from: 1500, to: 1501 })).toEqual({ start: 1, end: 3 });
  expect(timeDomain(list, { from: 800, to: 1500 })).toEqual({ start: 0, end: 0 });
  expect(timeDomain(list, { from: 1501, to: 3400 })).toBeUndefined();
  expect(timeDomain(list, { from: 3401, to: 5000 })).toBeUndefined();
  expect(timeDomain(list, { from: 3400, to: 5000 })).toEqual({ start: 4, end: 4 });
  expect(timeDomain(list, { from: 200, to: 1000 })).toBeUndefined();
  expect(timeDomain([], { from: 1000, to: 5000 })).toBeUndefined();
  expect(nearest(list, { start: 1, end: 3 }, 1500)).toBe(1);
  expect(nearest(list, { start: 1, end: 3 }, 6000)).toBe(3);
});
