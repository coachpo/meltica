import { checkedRecord } from '@/lib/checked-record';
import { z } from 'zod';
import type {
  MarketJob,
  SimulationSubmission,
  SimulationHeader,
  SimulationIntent,
  SimulationQueued,
  SimulationReport,
  SimulationIndex,
  SimulationSearch,
} from '@/lib/types';
import { requestJson } from './http';
import { confirmedOperation, type TaskLaunch } from './errors';
import {
  launchTask,
  marketWindowSchema,
  publicFeedSchema,
  marketInstrumentSchema,
  pointSchema,
  spanSchema,
} from './markets';

const stamp = z.int().nonnegative();
const decimal = z.string().regex(/^[+-]?\d+(\.\d+)?$/);
const sequence = z.string().regex(/^\d+$/);
const text = z.string();

// The report echoes the accepted decimal notation, including exponents.
const parameter = z.string().regex(/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/);
const scenario = z.object({
  cash: parameter,
  base: parameter,
  makerBps: parameter,
  takerBps: parameter,
  halfSpreadBps: parameter,
  slippageBps: parameter,
  participationPct: parameter,
  maintenanceBps: parameter,
  settlementBps: parameter,
  dataLatencyMs: stamp,
  orderLatencyMs: stamp,
  maxAgeMs: stamp,
  leverage: z.int().positive(),
});
const request = z.object({
  contract: z.int().positive().max(2147483647).optional(),
  window: marketWindowSchema,
  selector: text,
  config: checkedRecord(text, z.unknown()),
  seed: z.int(),
  parameters: scenario,
});
const header = z
  .object({
    id: z.uuid(),
    mode: z.enum(['paper', 'backtest']),
    key: text,
    feed: text,
    strategy: text,
    hash: text,
    tag: text,
    state: text,
    feedState: publicFeedSchema.optional(),
    started: stamp,
    finished: stamp.optional(),
    first: stamp.optional(),
    last: stamp.optional(),
    observations: stamp,
    orders: stamp,
    fills: stamp,
    currency: text,
    equity: decimal,
    pnl: decimal,
    maxDrawdownPct: decimal,
  })
  .refine(
    (h) => h.state !== 'settling' || (h.mode === 'paper' && !h.finished),
    'Settlement is provisional until the exchange value is known.',
  )
  .refine(
    (h) =>
      !h.feedState ||
      (h.mode === 'paper' && !h.finished && h.state !== 'saving' && h.state !== 'settling'),
    'Unexpected public feed status',
  );
// Invalid raw sizes and prices remain part of rejected instructions.
const order = z.object({
  id: text,
  side: text,
  type: text,
  quantity: text,
  price: text.optional(),
  tif: text.optional(),
  expireAt: z.int().optional(),
  sent: stamp,
  due: stamp,
  accepted: stamp.optional(),
  completed: stamp.optional(),
  cancelAt: stamp.optional(),
  state: text,
  reason: text.optional(),
  filled: decimal,
  average: decimal.optional(),
});
const fill = z.object({
  id: text,
  orderId: text,
  side: text,
  time: stamp,
  sequence,
  price: decimal,
  quantity: decimal,
  liquidity: text,
  fee: decimal,
  feeAsset: text,
});
const balance = z.object({
  cash: decimal,
  free: decimal,
  frozen: decimal,
  position: decimal,
  heldUnits: decimal,
  entry: decimal,
  margin: decimal,
  maintenance: decimal,
  equity: decimal,
  pnl: decimal,
  realized: decimal,
  unrealized: decimal,
  fees: decimal,
  funding: decimal,
});
const movement = z.object({
  time: stamp,
  kind: text,
  orderId: text.optional(),
  fillId: text.optional(),
  amount: decimal.optional(),
  reason: text.optional(),
  balance,
});
const sample = z.object({
  kind: z.enum(['market', 'mark', 'funding', 'settlement']),
  time: stamp,
  sequence,
  price: decimal.optional(),
  volume: decimal.optional(),
  mark: decimal,
  equity: decimal,
  position: decimal,
  pnl: decimal,
  realized: decimal,
  fees: decimal,
  funding: decimal,
  drawdownPct: decimal,
});
const result = z.object({
  orders: z.array(order),
  fills: z.array(fill),
  account: z.array(movement),
  curve: z.array(sample),
  balance,
  currency: text,
  initialEquity: decimal,
  maxDrawdownPct: decimal,
  halted: text.optional(),
});
export const simulationSchema = z
  .object({
    header,
    modelVersion: text,
    inputHash: text,
    instrument: marketInstrumentSchema,
    request,
    result,
    gaps: z.array(spanSchema),
    references: z.array(pointSchema),
    logs: z.array(text),
    logCount: stamp,
    message: text.optional(),
  })
  .refine(
    ({ header: h, instrument, request: req, result: r }) =>
      h.key === instrument.key &&
      h.key === req.window.key &&
      h.feed === req.window.feed &&
      h.orders === r.orders.length &&
      h.fills === r.fills.length &&
      h.currency === r.currency &&
      h.equity === r.balance.equity &&
      h.pnl === r.balance.pnl &&
      h.maxDrawdownPct === r.maxDrawdownPct,
    'Simulation report does not match the selected market or ledger',
  );

export function listSimulations(
  search: SimulationSearch = {},
  signal?: AbortSignal,
): Promise<SimulationIndex> {
  const offset = search.offset ?? 0;
  const limit = search.limit ?? 25;
  return requestJson({
    path: '/simulations',
    searchParams: search,
    signal,
    schema: z
      .object({ runs: z.array(header), total: stamp, active: stamp })
      .refine(
        ({ runs, active, total }) =>
          active <= total &&
          runs.length === Math.max(0, Math.min(total - offset, limit)) &&
          runs.filter((h) => !h.finished).length <= active &&
          new Set(runs.map((h) => h.id)).size === runs.length,
      ),
  });
}

export function getSimulation(id: string, signal?: AbortSignal): Promise<SimulationReport> {
  return requestJson({
    path: '/simulations/' + encodeURIComponent(id),
    schema: simulationSchema.refine((r) => r.header.id === id),
    gzipFor: 'application/json',
    signal,
    timeoutMs: 45000,
  });
}

export type Launch = { mode: SimulationHeader['mode']; payload: SimulationSubmission };
export function launchSimulation(
  { mode, payload }: Launch,
  remember?: (launch: TaskLaunch) => void,
  beforeSend?: () => void,
): Promise<MarketJob> {
  return launchTask({ kind: mode, payload }, remember, beforeSend);
}

export type PaperAction = { id: string } & ({ intent: SimulationIntent } | { cancel: string });
export function paperAction(
  input: PaperAction,
  beforeSend?: () => void,
): Promise<SimulationQueued> {
  const cancel = 'cancel' in input;
  const path =
    '/simulations/' +
    encodeURIComponent(input.id) +
    '/orders' +
    (cancel ? '/' + encodeURIComponent(input.cancel) + '/cancel' : '');
  return confirmedOperation(
    cancel
      ? 'Cancellation not confirmed. Check the order status before trying again.'
      : 'Paper order not confirmed. Check this session’s orders before placing another order.',
    () =>
      requestJson({
        path,
        beforeSend,
        method: 'POST',
        expectedStatus: 202,
        body: cancel ? undefined : input.intent,
        schema: z
          .object({ id: text.min(1), status: z.literal('queued') })
          .refine((v) => !cancel || v.id === input.cancel),
      }),
  );
}
