import { z } from 'zod';
import type {
  MarketScope,
  SimulationSubmission,
  MarketSeries,
  MarketWindow,
  MarketCursor,
  MarketSlice,
  MarketInstrument,
  MarketJob,
  MarketListing,
  MarketQuote,
  MarketInventory,
  MarketJobs,
  MarketFamilies,
  DiscoveryResult,
  TaskStop,
} from '@/lib/types';
import { requestJson, requestText } from './http';
import {
  confirmedOperation,
  MissingOperationReceipt,
  MissingTaskReceipt,
  type TaskLaunch,
} from './errors';

const timestamp = z.int().nonnegative();
const decimal = z.string().regex(/^[+-]?\d+(\.\d+)?$/);
const optional = decimal.optional();
export const spanSchema = z.object({ from: timestamp, to: timestamp });
export const seriesSchema = z.object({ key: z.string().min(1), feed: z.string().min(1) });
export const marketWindowSchema = seriesSchema.extend(spanSchema.shape);
export const marketInstrumentSchema = z
  .object({
    venue: z.string(),
    segment: z.string(),
    family: z.string().optional(),
    key: z.string().min(1),
    nativeId: z.string().min(1),
    category: z.string(),
    state: z.string(),
    listed: z.boolean(),
    observedAt: timestamp,
    retainedTermsAt: z.int().positive().optional(),
    listedAt: timestamp.optional(),
    continuousAt: timestamp.optional(),
    expires: timestamp.optional(),
    base: z.string().optional(),
    quote: z.string().optional(),
    settle: z.string().optional(),
    contractType: z.string().optional(),
    face: optional,
    faceCurrency: z.string().optional(),
    multiplier: optional,
    strike: optional,
    option: z.string().optional(),
    rule: z.string().optional(),
    assetClass: z.string().optional(),
    tick: optional,
    step: optional,
    minimum: optional,
    maximum: optional,
    marketMinimum: optional,
    marketMaximum: optional,
    marketStep: optional,
    minPrice: optional,
    maxPrice: optional,
    minNotional: optional,
    maxNotional: optional,
    marketCapUsdt: optional,
    maxLimitUsd: optional,
    maxMarketUsd: optional,
    minMarketNotional: optional,
    maxMarketNotional: optional,
    bidUpper: optional,
    bidLower: optional,
    askUpper: optional,
    askLower: optional,
    bandMinutes: z.int().nonnegative().optional(),
    notionalMinutes: z.int().nonnegative().optional(),
    maxOrders: z.int().nonnegative().optional(),
    tickBands: z.array(z.object({ minPx: decimal, maxPx: decimal, tickSz: decimal })).optional(),
    orderTypes: z.array(z.string()).optional(),
    feeds: z.array(z.string()),
    model: z.enum(['spot', 'future', 'longOption', 'quotes']),
  })
  .refine(
    (value) => value.key === [value.venue, value.segment, value.nativeId].join(':'),
    'Market identity mismatch',
  )
  .refine(
    ({ listed, observedAt, retainedTermsAt }) =>
      retainedTermsAt === undefined || (!listed && retainedTermsAt <= observedAt),
    'Inconsistent retained market terms',
  );

const cursorSchema = z.object({ time: timestamp, sequence: z.string().regex(/^\d+$/) });
export const pointSchema = cursorSchema.extend({
  origin: z.string(),
  received: timestamp,
  price: decimal,
  quantity: optional,
  open: optional,
  high: optional,
  low: optional,
  side: z.string().optional(),
  firstId: z.string().optional(),
  lastId: z.string().optional(),
});
export const marketSliceSchema = marketWindowSchema.extend({
  items: z.array(pointSchema),
  gaps: z.array(spanSchema),
  next: cursorSchema.optional(),
});
export const publicFeedSchema = z.enum([
  'connecting',
  'listening',
  'streaming',
  'reconnecting',
  'repairing',
]);

export const marketJobSchema = z
  .object({
    id: z.uuidv4(),
    launchId: z.uuidv4().optional(),
    kind: z.string(),
    window: marketWindowSchema,
    started: timestamp,
    updated: timestamp,
    finished: timestamp.optional(),
    state: z.string(),
    feedState: publicFeedSchema.optional(),
    received: z.int().nonnegative(),
    written: z.int().nonnegative(),
    pages: z.int().nonnegative(),
    reconnects: z.int().nonnegative(),
    repairs: z.int().nonnegative(),
    gaps: z.array(spanSchema).nullable(),
    latest: pointSchema.optional(),
    message: z.string().optional(),
  })
  .refine(
    (j) =>
      !j.feedState ||
      (j.kind === 'paper' && !j.finished && j.state !== 'saving' && j.state !== 'settling'),
    'Unexpected public feed status',
  );

export interface MarketSearch {
  venue?: string;
  segment?: string;
  family?: string;
  category?: string;
  retired?: boolean;
  q?: string;
  limit?: number;
  offset?: number;
}

export function fetchFamilies(scope: MarketScope, signal?: AbortSignal): Promise<MarketFamilies> {
  return requestJson({
    path: '/markets/families',
    searchParams: { ...scope },
    schema: z.object({ families: z.array(z.string()) }),
    signal,
  });
}

export function discoverMarkets(
  scope: MarketScope,
  beforeSend?: () => void,
): Promise<DiscoveryResult> {
  return requestJson({
    beforeSend,
    path: '/markets/discover',
    method: 'POST',
    body: scope,
    timeoutMs: 45_000,
    schema: z.object({ count: z.int().nonnegative() }),
  });
}

export function fetchMarkets(search: MarketSearch, signal?: AbortSignal): Promise<MarketListing> {
  return requestJson({
    path: '/markets/instruments',
    searchParams: { ...search },
    signal,
    schema: z
      .object({ items: z.array(marketInstrumentSchema), total: z.int().nonnegative() })
      .refine(
        ({ items, total }) =>
          items.length === Math.min(search.limit ?? 50, Math.max(0, total - (search.offset ?? 0))),
      ),
  });
}

export function fetchMarket(key: string, signal?: AbortSignal): Promise<MarketInstrument> {
  return requestJson({
    path: '/markets/instrument',
    searchParams: { key },
    signal,
    schema: marketInstrumentSchema.refine((i) => i.key === key),
  });
}

export function fetchQuote(key: string, signal?: AbortSignal): Promise<MarketQuote> {
  return requestJson({
    path: '/markets/quote',
    searchParams: { key },
    signal,
    schema: z.object({
      key: z.literal(key),
      time: timestamp.optional(),
      received: timestamp,
      bid: optional,
      ask: optional,
      bidSize: optional,
      askSize: optional,
    }),
  });
}

export function fetchInventory(signal?: AbortSignal): Promise<MarketInventory> {
  return requestJson({
    path: '/markets/inventory',
    signal,
    schema: z.object({
      series: z.array(
        seriesSchema.extend({
          first: timestamp,
          last: timestamp,
          count: z.int().nonnegative(),
        }),
      ),
      bytes: z.int().nonnegative(),
    }),
  });
}

function sameWindow(a: MarketWindow, b: MarketWindow) {
  return a.key === b.key && a.feed === b.feed && a.from === b.from && a.to === b.to;
}

export function fetchMarketEvents(
  window: MarketWindow,
  cursor?: MarketCursor,
  signal?: AbortSignal,
): Promise<MarketSlice> {
  return requestJson({
    path: '/markets/events',
    searchParams: { ...window, cursorTime: cursor?.time, cursorId: cursor?.sequence, limit: 50000 },
    signal,
    timeoutMs: 30_000,
    schema: marketSliceSchema.refine((page) => sameWindow(page, window)),
  });
}

const replayHeader = z.object({
  instrument: marketInstrumentSchema,
  window: marketWindowSchema,
  gaps: z.array(spanSchema),
});

function replayLine(line: string): unknown {
  try {
    return JSON.parse(line);
  } catch {
    throw new Error('Replay was interrupted.');
  }
}

export async function fetchReplay(window: MarketWindow) {
  const data = await requestText({
    path: '/markets/replay',
    gzipFor: 'application/x-ndjson',
    searchParams: { ...window, speed: 0 },
    timeoutMs: 60_000,
  });
  // Check the envelope against this request without materializing up to
  // 250,000 observations on the UI thread. Return the original NDJSON.
  const trimmed = data.trimEnd();
  const end = trimmed.lastIndexOf('\n');
  if (
    end < 0 ||
    !z.object({ complete: z.literal(true) }).safeParse(replayLine(trimmed.slice(end + 1))).success
  )
    throw new Error('Replay was interrupted.');
  const header = replayHeader.safeParse(replayLine(trimmed.slice(0, trimmed.indexOf('\n'))));
  if (
    !header.success ||
    header.data.instrument.key !== window.key ||
    !sameWindow(header.data.window, window) ||
    !header.data.gaps.every(
      ({ from, to }, index, gaps) =>
        from >= (index ? gaps[index - 1].to : window.from) && from < to && to <= window.to,
    )
  )
    throw new Error(
      'Replay metadata does not match the requested market, feed or range. Read local data again.',
    );
  return { text: data, gaps: header.data.gaps };
}

export type Capture =
  { kind: 'history'; payload: MarketWindow } | { kind: 'record'; payload: MarketSeries };

export function startMarketTask(
  request: Capture,
  remember?: (launch: TaskLaunch) => void,
  beforeSend?: () => void,
): Promise<MarketJob> {
  return launchTask(request, remember, beforeSend);
}

function matchesLaunch(job: MarketJob, launch: TaskLaunch) {
  return (
    job.launchId === launch.launchId &&
    job.kind === launch.kind &&
    sameWindow(job.window, launch.window)
  );
}

export async function lookupTask(launch: TaskLaunch) {
  const { jobs } = await fetchJobs();
  const found = jobs.filter((j) => j.launchId === launch.launchId);
  return found.length === 1 && matchesLaunch(found[0], launch) ? found[0] : null;
}

// Never guess by instrument or time: another operator may have run the
// same scenario. Read back only the original command, never replay a POST.
export async function launchTask(
  request: Capture | { kind: 'paper' | 'backtest'; payload: SimulationSubmission },
  remember?: (launch: TaskLaunch) => void,
  beforeSend?: () => void,
): Promise<MarketJob> {
  const { kind, payload: body } = request;
  const window =
    kind === 'record'
      ? { key: body.key, feed: body.feed, from: 0, to: 0 }
      : kind === 'history'
        ? body
        : body.window;
  if (!globalThis.crypto?.randomUUID) throw new Error('Use HTTPS or localhost to start a task.');
  const launch: TaskLaunch = { launchId: crypto.randomUUID(), kind, window };
  const root = kind === 'paper' || kind === 'backtest' ? '/simulations/' : '/markets/';
  try {
    return await confirmedOperation('Task start not confirmed', () =>
      requestJson({
        beforeSend() {
          beforeSend?.();
          remember?.(launch);
        },
        path: root + kind,
        method: 'POST',
        expectedStatus: 202,
        headers: { 'X-Meltica-Launch-ID': launch.launchId },
        body,
        schema: marketJobSchema.refine((j) => matchesLaunch(j, launch)),
      }),
    );
  } catch (error) {
    if (!(error instanceof MissingOperationReceipt)) throw error;
    const recovered = await lookupTask(launch).catch(() => null);
    if (recovered) return recovered;
    throw new MissingTaskReceipt(launch, error);
  }
}

export function fetchJobs(signal?: AbortSignal): Promise<MarketJobs> {
  return requestJson({
    path: '/markets/jobs',
    signal,
    schema: z.object({ jobs: z.array(marketJobSchema) }),
  });
}

export function stopJob(id: string, beforeSend?: () => void): Promise<TaskStop> {
  return confirmedOperation(
    'Stop not confirmed. Check the original task before trying again.',
    () =>
      requestJson({
        beforeSend,
        path: '/markets/jobs/' + encodeURIComponent(id),
        method: 'DELETE',
        expectedStatus: 202,
        schema: z.object({ status: z.literal('stopping') }),
      }),
  );
}
