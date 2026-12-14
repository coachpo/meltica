import type { MarketSpan, SimulationFill } from '@/lib/types';

export type Metric =
  | 'price'
  | 'volume'
  | 'mark'
  | 'equity'
  | 'pnl'
  | 'drawdownPct'
  | 'position'
  | 'realized'
  | 'funding'
  | 'fees';
export type Point = { time: number; sequence: string; kind: string } & Partial<
  Record<Metric, string>
>;
export type TimelineSource = 'archive' | 'backtest' | 'paper';
export type Domain = { start: number; end: number };
// Offsets are local to one response. Backfills can insert an earlier
// trade or push an event to the next page without changing its identity.
export type Selection = MarketSpan | { first: Point; last: Point };
export type Marker = { index: number; fill: SimulationFill };
export type Track = {
  points: readonly Point[];
  breaks: Uint8Array;
  markers: Marker[];
  unplaced: number;
  gaps: MarketSpan[];
  byIndex: Map<number, SimulationFill[]>;
};
export type Vertex = { index: number; value: bigint; move: boolean };

function address(time: number, sequence: string) {
  return time + ':' + sequence;
}

// Equal timestamps are common on active feeds. Match a fill only to its
// market record, not to an adjacent trade or a simultaneous funding mark.
export function track(
  points: readonly Point[],
  gaps: readonly MarketSpan[],
  fills: readonly SimulationFill[],
  source: TimelineSource,
): Track {
  const events = new Map<string, number>();
  // Don't build an address for every observation in a sparse backtest.
  // Sequences are a prefilter only; matching still requires the timestamp.
  const filledSequences = new Set(fills.map((fill) => fill.sequence));
  const breaks = new Uint8Array(points.length);
  const intervals = [...gaps].sort((a, b) => a.from - b.from);
  let cursor = 0;
  for (let n = 0; n < points.length; n++) {
    const p = points[n];
    if (p.kind === 'market' && filledSequences.has(p.sequence))
      events.set(address(p.time, p.sequence), n);
    if (!n) continue;
    const previous = points[n - 1];
    if (previous.time > p.time) throw Error('Event times are out of order.');
    while (cursor < intervals.length && intervals[cursor].to <= previous.time) cursor++;
    const gap = intervals[cursor];
    if (!gap || gap.from > p.time) continue;
    // A paper interruption begins at the last accepted print. Preserve
    // the incoming trace, but not a tie at the same millisecond. Archive
    // gaps instead include their first millisecond of unverified data.
    const acceptedEdge =
      source === 'paper' && p.kind === 'market' && gap.from === p.time && previous.time < p.time;
    if (!acceptedEdge) breaks[n] = 1;
  }
  const markers: Marker[] = [];
  const byIndex = new Map<number, SimulationFill[]>();
  for (const fill of fills) {
    const index = events.get(address(fill.time, fill.sequence));
    if (index === undefined) continue;
    markers.push({ index, fill });
    const group = byIndex.get(index) ?? [];
    group.push(fill);
    byIndex.set(index, group);
  }
  return {
    points,
    breaks,
    markers,
    byIndex,
    gaps: intervals,
    unplaced: fills.length - markers.length,
  };
}

// A single trade can complete several orders. Navigating by event index
// alone would skip every other fill attached to the same observation.
export function stepFill(markers: readonly Marker[], index: number, step: 1 | -1, id?: string) {
  if (!markers.length) return;
  if (id) {
    const n = markers.findIndex((m) => m.index === index && m.fill.id === id);
    if (n >= 0) return markers[(n + step + markers.length) % markers.length];
  }
  return step > 0
    ? (markers.find((m) => m.index > index) ?? markers[0])
    : (markers.findLast((m) => m.index < index) ?? markers.at(-1));
}

export function clip(start: number, count: number, length: number): Domain {
  const span = Math.min(length, Math.max(1, count));
  const left = Math.max(0, Math.min(length - span, start));
  return { start: left, end: left + span - 1 };
}

export function viewport(points: readonly Point[], d: Domain, width: number) {
  const min = points[d.start].time,
    max = points[d.end].time;
  const span = max - min;
  return {
    min,
    max,
    width,
    x: (ms: number) =>
      span === 0 ? width / 2 : Math.min(width, Math.max(0, ((ms - min) / span) * width)),
    at: (fraction: number) => min + Math.max(0, Math.min(1, fraction)) * span,
  };
}

// A time selection cannot split observations that share a timestamp.
// Keep exchange sequence and reference order within each boundary.
function lowerBound(points: readonly Point[], ms: number, left = 0, right = points.length) {
  while (left < right) {
    const mid = (left + right) >>> 1;
    if (points[mid].time < ms) left = mid + 1;
    else right = mid;
  }
  return left;
}

export function timeDomain(points: readonly Point[], { from, to }: MarketSpan): Domain | undefined {
  const start = lowerBound(points, from);
  const limit = lowerBound(points, to, start);
  return start < limit ? { start, end: limit - 1 } : undefined;
}

export function eventIndex(
  points: readonly Point[],
  value: Pick<Point, 'time' | 'sequence' | 'kind'>,
) {
  for (
    let i = lowerBound(points, value.time);
    i < points.length && points[i].time === value.time;
    i++
  ) {
    if (points[i].sequence === value.sequence && points[i].kind === value.kind) return i;
  }
}
export function selectedRange(points: readonly Point[], selection: Selection): Domain | undefined {
  if ('from' in selection) return timeDomain(points, selection);
  const start = eventIndex(points, selection.first),
    end = eventIndex(points, selection.last);
  if (start !== undefined && end !== undefined && start <= end) return { start, end };
}

export function nearest(points: readonly Point[], { start, end }: Domain, ms: number) {
  const left = lowerBound(points, ms, start, end);
  return left > start && ms - points[left - 1].time < points[left].time - ms ? left - 1 : left;
}

type Scale = ReturnType<typeof viewport>;

// Gateway values are plain decimal strings. Round only the final pixel
// coordinate. Subtracting two large balances as JS numbers can erase the
// very P&L movement a zoomed-in chart is meant to reveal.
const zero = BigInt(0);
function precision(value?: string) {
  if (!value) return 0;
  const at = value.indexOf('.');
  return at < 0 ? 0 : value.length - at - 1;
}
function fixed(raw: string, places: number) {
  if (!places) return BigInt(raw);
  return BigInt(raw.replace('.', '') + '0'.repeat(places - precision(raw)));
}
function decimal(units: bigint, places: number) {
  if (!places) return String(units);
  const digits = String(units < zero ? -units : units).padStart(places + 1, '0');
  const fraction = digits.slice(-places).replace(/0+$/, '');
  return (units < zero ? '-' : '') + digits.slice(0, -places) + (fraction ? '.' + fraction : '');
}

// Bound line complexity by horizontal resolution without averaging away
// spikes. Bucket boundaries never span a gap or missing observation. Emit
// real first, minimum, maximum and last samples in chronological order.
export function reduce(
  data: Track,
  range: Domain,
  scale: Scale,
  metric: Metric,
  markers: Marker[] = [],
) {
  const vertices: Vertex[] = [];
  let places = 0;
  for (let n = range.start; n <= range.end; n++)
    places = Math.max(places, precision(data.points[n][metric]));
  for (const entry of markers) places = Math.max(places, precision(entry.fill.price));
  let min = zero,
    max = zero,
    bucket = -1,
    move = true;
  let first = -1,
    last = -1,
    low = -1,
    high = -1;
  let bottom = 0,
    top = 0;
  // Different decimals can round to the same number. Resolve ties at
  // full precision and compute the axis from the exact retained extrema.
  const below = (a: string, b: string) => a !== b && fixed(a, places) < fixed(b, places);
  const flush = () => {
    if (first < 0) return;
    const positions = [first, Math.min(low, high), Math.max(low, high), last];
    for (let j = 0; j < positions.length; j++) {
      const index = positions[j];
      if (index === positions[j - 1]) continue;
      const value = fixed(data.points[index][metric]!, places);
      if (!vertices.length || value < min) min = value;
      if (!vertices.length || value > max) max = value;
      vertices.push({ index, value, move });
      move = false;
    }
    first = -1;
  };
  for (let n = range.start; n <= range.end; n++) {
    const p = data.points[n];
    const raw = p[metric];
    const bin = Math.floor(scale.x(p.time));
    if (data.breaks[n] || !raw) {
      flush();
      move = true;
      if (!raw) continue;
    }
    if (bin !== bucket) {
      flush();
      bucket = bin;
    }
    const value = Number(raw);
    if (first < 0) {
      first = low = high = n;
      bottom = top = value;
    } else if (value < bottom || (value === bottom && below(raw, data.points[low][metric]!))) {
      bottom = value;
      low = n;
    } else if (value > top || (value === top && below(data.points[high][metric]!, raw))) {
      top = value;
      high = n;
    }
    last = n;
  }
  flush();
  return { vertices, min, max, places };
}

function xy(x: number, y: number) {
  return Math.round(x * 100) / 100 + ',' + Math.round(y * 100) / 100;
}

export function project(
  data: Track,
  range: Domain,
  scale: Scale,
  metric: Metric,
  height: number,
  showFills: boolean,
) {
  const markers =
    metric === 'price' && showFills
      ? data.markers.filter((m) => m.index >= range.start && m.index <= range.end)
      : [];
  const reduced = reduce(data, range, scale, metric, markers);
  if (!reduced.vertices.length) return;
  let { min, max } = reduced;
  const { places } = reduced;
  for (const { fill } of markers) {
    const price = fixed(fill.price, places);
    if (price < min) min = price;
    if (price > max) max = price;
  }
  const bars = metric === 'volume';
  const invert = metric === 'drawdownPct';
  if (bars || invert || metric === 'pnl' || metric === 'position' || metric === 'funding') {
    if (min > zero) min = zero;
    if (max < zero) max = zero;
  }
  const y = (value: bigint) => {
    if (min === max) return bars ? height - 6 : invert ? 6 : height / 2;
    const rate = Number(value - min) / Number(max - min);
    return 6 + (height - 12) * (invert ? rate : 1 - rate);
  };
  const x = (index: number) => scale.x(data.points[index].time);
  let line = '',
    dots = '';
  const vertices = reduced.vertices;
  for (let n = 0; n < vertices.length; n++) {
    const p = vertices[n];
    const coords = xy(x(p.index), y(p.value));
    if (bars) line += 'M' + coords + 'V' + y(zero);
    else {
      line += (p.move ? 'M' : 'L') + coords;
      if (p.move && (!vertices[n + 1] || vertices[n + 1].move)) dots += 'M' + coords + 'h0';
    }
  }
  let buys = '',
    sells = '';
  // One marker per fill at its own price, including multiple partial
  // matches on a single observation. Selection still uses unsampled data.
  const dense = markers.length > scale.width / 6;
  for (const { index, fill } of markers) {
    const here = 'M' + xy(x(index), y(fixed(fill.price, places)));
    if (fill.side === 'BUY') buys += here + (dense ? 'l2,3h-4z' : 'l4,6h-8z');
    else sells += here + (dense ? 'l2,-3h-4z' : 'l4,-6h-8z');
  }
  return {
    line,
    dots,
    buys,
    sells,
    dense,
    count: markers.length,
    markerY: (value: string) => y(fixed(value, places)),
    top: decimal(invert ? min : max, places),
    bottom: decimal(invert ? max : min, places),
    delta: decimal(max - min, places),
    zero: min < 0 && max > 0 ? y(zero) : undefined,
  };
}
