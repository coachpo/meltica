import { z } from 'zod';
import { contextStatusSchema, errorPayloadSchema } from './schemas';
import type { ControlRevision, ContextStatus } from '@/lib/types';
import { bindAccess, requestJson, reportUnverifiedContext, type BaseRequestOptions } from './http';

export type Reviewed<T> = { revision: string; input: T };
// Server revisions and the lifetime of a particular UI decision are
// independent. Only the revision belongs in the wire document.
export type FromReview = Required<Pick<BaseRequestOptions, 'beforeSend'>>;
export type ReviewedWrite<T> = Reviewed<T> & FromReview;

const controlSchema = contextStatusSchema.safeExtend({
  revision: z.string().min(1),
}) satisfies z.ZodType<ControlRevision>;

function readControl(signal?: AbortSignal) {
  return requestJson({
    path: '/control/revision',
    signal,
    expectedStatus: 200,
    controlDocument: true,
    schema: controlSchema,
  });
}

// Only the status may be cached, never a revision for a later approval.
export async function fetchContextStatus(signal?: AbortSignal): Promise<ContextStatus> {
  return contextStatusSchema.parse(await readControl(signal));
}

// Capture before reading the reviewed resources. A conflict requires another
// explicit review; never fetch a replacement revision after the checks.
export async function beginReview() {
  const stillCurrent = bindAccess();
  const data = await readControl();
  stillCurrent();
  if (data.contextState !== 'ready') reportUnverifiedContext(contextStatusSchema.parse(data));
  return data.revision;
}

export async function readReview<T>(read: () => Promise<T>): Promise<Reviewed<T>> {
  const stillCurrent = bindAccess();
  const revision = await beginReview();
  const input = await read();
  stillCurrent();
  return { revision, input };
}

// A 503 may also carry an incomplete provider change or a gateway write
// freeze. Preserve those reports; never infer a pre-write refusal from a
// damaged or contradictory receipt.
export const connectionUnavailableSchema = z.union([
  z.strictObject({
    status: z.literal('error'),
    error: z.literal('transfer_review_unavailable'),
    message: z.string().trim().min(1),
  }),
  errorPayloadSchema.refine((value) => value.error !== 'transfer_review_unavailable'),
]);

export function controlHeaders(revision: string, transferReview?: string) {
  if (!revision) throw new Error('Review this action before submitting.');
  return {
    'X-Meltica-Revision': revision,
    ...(transferReview && { 'X-Meltica-Transfer-Review': transferReview }),
  };
}
