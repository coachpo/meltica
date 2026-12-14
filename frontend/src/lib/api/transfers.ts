import { z } from 'zod';
import { requestJson } from './http';
import {
  sameInstruction,
  sameTransferTerms,
  continuesRecord,
  matchesTransferState,
  type TransferTerms,
} from '../transfer-evidence';
import type {
  TransferCheck,
  TransferProfile,
  TransferImpact,
  TransferIndex,
  TransferIntent,
  TransferRecord,
  TransferReview,
  TransferStatus,
  TransferConfirmation,
} from '@/lib/types';

const name = z.string().min(1);
const permission = z.enum(['granted', 'denied', 'conditional', 'unknown']);
const decimal = z.string().regex(/^\d+(?:\.\d+)?$/);
const stamp = z.int().nonnegative();
const target = z.object({
  provider: name,
  venue: z.enum(['okx', 'binance']),
  account: name,
  mode: name,
  dependents: z.array(
    z.object({
      provider: name,
      id: name,
      originId: z.uuid(),
      running: z.boolean(),
      dryRun: z.boolean(),
    }),
  ),
});
const route = z.object({ from: name, to: name });
const profile = target
  .extend({
    wallets: z.array(name),
    routes: z.array(route),
    spotPermission: permission,
    transferPermission: permission,
  })
  .refine((a) =>
    a.routes.every(
      (r) => r.from !== r.to && a.wallets.includes(r.from) && a.wallets.includes(r.to),
    ),
  );
const terms = target.extend({
  ...route.shape,
  id: z.uuid(),
  asset: name,
  amount: decimal,
  available: decimal,
  basis: name,
  checked: stamp,
  expires: stamp,
});
const review = terms.extend({ proof: z.string().regex(/^[0-9a-f]{64}$/) });
export function reviewedTerms(input: TransferReview): TransferTerms {
  // Project onto the approved public fields. The proof stays with the
  // single confirmation, not the recovery record.
  return terms.parse(input);
}

const record = z
  .strictObject({
    ...terms.shape,
    journalVersion: z.string().regex(/^[1-9][0-9]*$/),
    state: z.enum(['unknown', 'pending', 'succeeded', 'failed']),
    requested: stamp,
    updated: stamp,
    code: name.optional(),
    venueId: name.optional(),
  })
  .refine(
    (row) =>
      row.from !== row.to &&
      row.checked < row.expires &&
      (row.state !== 'succeeded' || !!row.venueId) &&
      (row.code !== 'not_sent' || (row.state === 'failed' && !row.venueId)) &&
      (row.code !== 'result_not_persisted' || row.state === 'unknown') &&
      (!['awaiting_dispatch', 'dispatch_unconfirmed'].includes(row.code ?? '') ||
        (row.state === 'unknown' && !row.venueId)),
  );
const stored = record.refine((r) => r.code !== 'result_not_persisted');

const path = '/transfers';
export function transferStatus(signal?: AbortSignal): Promise<TransferStatus> {
  return requestJson({
    expectedStatus: 200,
    controlDocument: true,
    path: path + '/status',
    signal,
    schema: z
      .strictObject({ enabled: z.boolean(), history: z.boolean() })
      .refine((s) => !s.enabled || s.history),
  });
}

const hold = z
  .strictObject({
    id: z.uuidv4(),
    provider: name,
    venue: target.shape.venue,
    account: name,
    ...route.shape,
    asset: name,
    amount: decimal.regex(/[1-9]/),
    state: z.enum(['pending', 'unknown']),
    reviewKey: z.string().regex(/^[0-9a-f]{64}$/),
  })
  .refine((r) => r.from !== r.to);

// Never approve a page of history as the complete impact of a replacement.
export function fetchTransferImpact(
  providers: string[],
  signal?: AbortSignal,
): Promise<TransferImpact> {
  const aliases = new Set(providers);
  return requestJson({
    expectedStatus: 200,
    controlDocument: true,
    path: path + '/impact',
    authenticatedRead: true,
    signal,
    searchParams: { provider: providers },
    schema: z.strictObject({
      providers: z
        .array(name)
        .min(1)
        .refine(
          (names) =>
            names.length === aliases.size &&
            new Set(names).size === names.length &&
            names.every((n) => aliases.has(n)),
        ),
      transfers: z
        .array(hold)
        .refine(
          (rows) =>
            rows.every((r) => aliases.has(r.provider)) &&
            new Set(rows.map((r) => r.id)).size === rows.length &&
            new Set(rows.map((r) => r.reviewKey)).size === rows.length,
        ),
    }),
  });
}

export interface TransferFilter {
  provider?: string;
  state?: TransferRecord['state'] | 'unresolved';
  q?: string;
  limit?: number;
  offset?: number;
}
export function listTransfers(
  filter: TransferFilter = {},
  signal?: AbortSignal,
): Promise<TransferIndex> {
  return requestJson({
    expectedStatus: 200,
    controlDocument: true,
    path,
    authenticatedRead: true,
    signal,
    searchParams: { ...filter },
    schema: z.object({
      offset: z.literal(filter.offset ?? 0),
      more: z.boolean(),
      transfers: z
        .array(stored)
        .refine(
          (rows) =>
            new Set(rows.map((r) => r.id)).size === rows.length &&
            rows.length <= (filter.limit ?? 25),
        )
        .refine((rows) =>
          rows.every(
            (r) =>
              (!filter.provider || r.provider === filter.provider) &&
              matchesTransferState(r, filter.state),
          ),
        ),
    }),
  });
}
export function getTransfer(id: string, signal?: AbortSignal): Promise<TransferRecord> {
  return requestJson({
    expectedStatus: 200,
    controlDocument: true,
    path: path + '/' + encodeURIComponent(id),
    authenticatedRead: true,
    signal,
    schema: stored.refine((r) => r.id === id),
  });
}
export function inspectAccount(provider: string): Promise<TransferProfile> {
  return requestJson({
    expectedStatus: 200,
    controlDocument: true,
    method: 'POST',
    path: path + '/inspect',
    body: { provider },
    timeoutMs: 30000,
    schema: profile.refine((a) => a.provider === provider),
  });
}
export function reviewTransfer(input: TransferIntent): Promise<TransferReview> {
  return requestJson({
    expectedStatus: 200,
    controlDocument: true,
    method: 'POST',
    path: path + '/review',
    body: input,
    timeoutMs: 30000,
    schema: review.refine((r) => sameInstruction(input, r) && r.checked < r.expires),
  });
}
export function submitTransfer(
  body: TransferConfirmation,
  beforeSend?: () => void,
): Promise<TransferRecord> {
  const v = body.review;
  return requestJson({
    beforeSend,
    expectedStatus: 200,
    controlDocument: true,
    method: 'POST',
    path,
    body,
    timeoutMs: 30000,
    schema: record.refine((r) => sameTransferTerms(v, r)),
  });
}
export function checkTransfer(
  prior: TransferRecord,
  beforeSend?: () => void,
): Promise<TransferRecord> {
  return requestJson({
    beforeSend,
    expectedStatus: 200,
    controlDocument: true,
    method: 'POST',
    path: path + '/' + encodeURIComponent(prior.id) + '/check',
    body: {
      scope: prior.code === 'awaiting_dispatch' ? 'local' : 'exchange',
    } satisfies TransferCheck,
    timeoutMs: 30000,
    schema: stored.refine((r) => continuesRecord(prior, r)),
  });
}
