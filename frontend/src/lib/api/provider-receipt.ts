import { z } from 'zod';
import type {
  InstanceSummary,
  Provider,
  ProviderDetail,
  ProviderProgressReceipt,
  ProviderRequest,
} from '@/lib/types';
import { isSensitiveSettingKey, redactSettings, sameSettings } from '@/lib/settings';
import {
  ApiError,
  PartialOperationReceipt,
  confirmedOperation,
  transferReviewProblem,
  isUnverifiedContext,
  MissingOperationReceipt,
} from './errors';
import { contextStatusSchema, providerDetailSchema, providerStatusSchema } from './schemas';

export type ProviderTarget = {
  provider: Provider;
  dependents: Pick<InstanceSummary, 'id' | 'originId'>[];
};

// Matching a name alone is not sufficient: both the provider and its
// dependent instances can be removed and re-created with the same names.
const changeSchema = z.object({
  stage: z.enum(['startup', 'dependents', 'disconnect']),
  name: z.string().min(1),
  identifier: z.string().min(1),
  revision: z.string().min(1),
  status: providerStatusSchema,
  pendingStop: z.boolean(),
  dependents: z.array(
    z.object({
      id: z.string().min(1),
      originId: z.uuid(),
      attempted: z.boolean(),
      running: z.boolean(),
      pendingStop: z.boolean(),
    }),
  ),
});
const progressSchema = z.object({
  status: z.literal('error'),
  message: z.string(),
  error: z.enum([
    'provider_start_incomplete',
    'provider_stop_incomplete',
    'context_change_unverified',
    'context_restore_unverified',
  ]),
  details: contextStatusSchema.safeExtend({ providerChange: changeSchema }),
}) satisfies z.ZodType<ProviderProgressReceipt>;

export class ProviderProgressError extends PartialOperationReceipt {
  readonly change: ProviderProgressReceipt['details']['providerChange'];
  constructor(receipt: ProviderProgressReceipt, status: number) {
    super(receipt.message, { status, payload: receipt });
    this.name = 'ProviderProgressError';
    this.change = receipt.details.providerChange;
  }
}

type Save = { settings: ProviderRequest; target?: ProviderTarget };
type Action = { action: 'start' | 'stop'; target: ProviderTarget };
export const unconfirmedProvider =
  'The connection change was not confirmed. Check the original name, settings and running state before a new review.';

function matchesProgress(data: ProviderProgressReceipt, review: Save | Action, status: number) {
  const { contextState, providerChange: c } = data.details;
  const before = review.target?.provider;
  if (status === 503) {
    if (
      data.error !==
        (contextState === 'change_unverified'
          ? 'context_change_unverified'
          : 'context_restore_unverified') ||
      contextState === 'ready'
    )
      return false;
  } else if (
    status !== 409 ||
    data.error !==
      (c.stage === 'startup' ? 'provider_start_incomplete' : 'provider_stop_incomplete')
  )
    return false;
  if (c.pendingStop && c.status !== 'stopped') return false;
  if (c.stage === 'startup') {
    return (
      'settings' in review &&
      (status === 409
        ? contextState === 'ready'
        : contextState === 'change_unverified' &&
          !!data.details.uncertainProviders?.includes(c.name)) &&
      review.settings.enabled !== false &&
      c.name === review.settings.name &&
      c.identifier === review.settings.adapter.identifier &&
      c.revision !== before?.revision &&
      c.status === (before ? 'stopped' : 'pending') &&
      !c.pendingStop &&
      !c.dependents.length
    );
  }
  if (
    !before ||
    c.name !== before.name ||
    c.identifier !== before.identifier ||
    c.revision !== before.revision
  )
    return false;
  if ('action' in review ? review.action !== 'stop' : c.stage !== 'dependents') return false;
  const stoppedConnection = c.stage === 'disconnect';
  if (
    stoppedConnection
      ? c.status !== 'stopped'
      : c.status !== before.status || c.pendingStop !== before.pendingStop
  )
    return false;
  const owners = new Map(review.target!.dependents.map((row) => [row.id, row.originId]));
  if (c.dependents.length !== owners.size) return false;
  let skipped = false;
  let lastAttemptPending = false;
  for (const d of c.dependents) {
    if (owners.get(d.id) !== d.originId || (d.running && d.pendingStop)) return false;
    owners.delete(d.id);
    // Stops run in inventory order. A disconnect follows only a complete
    // drain; the last attempted stop of an interrupted drain needs cleanup.
    if (d.attempted) {
      if (skipped || d.running) return false;
      lastAttemptPending = d.pendingStop;
    } else {
      if (stoppedConnection) return false;
      skipped = true;
    }
  }
  return stoppedConnection
    ? c.pendingStop || c.dependents.some((d) => d.pendingStop)
    : lastAttemptPending;
}

export async function confirmedProvider(
  review: Save | Action,
  send: () => Promise<ProviderDetail>,
) {
  try {
    return await confirmedOperation(
      unconfirmedProvider,
      send,
      'settings' in review && review.target ? (error) => !!transferReviewProblem(error) : undefined,
    );
  } catch (error) {
    if (!(error instanceof ApiError) || !error.payload || !error.status) throw error;
    const { payload, status } = error;
    if (
      payload.error !== 'provider_start_incomplete' &&
      payload.error !== 'provider_stop_incomplete' &&
      !payload.details?.providerChange
    )
      throw error;
    const receipt = progressSchema.safeParse(payload);
    if (receipt.success && matchesProgress(receipt.data, review, status))
      throw new ProviderProgressError(receipt.data, status);
    // A damaged progress report cannot lift a gateway-wide write freeze.
    if (isUnverifiedContext(error)) throw error;
    throw new MissingOperationReceipt(unconfirmedProvider, error);
  }
}

// The gateway recursively drops blank settings before applying the
// credential policy. Compare the public projection, never secret values.
function sanitized(value: unknown): unknown {
  if (value == null) return;
  if (typeof value === 'string') return value.trim() || undefined;
  if (typeof value !== 'object') return value;
  if (Array.isArray(value)) {
    const items = value.map(sanitized).filter((item) => item !== undefined);
    return items.length ? items : undefined;
  }
  const settings: Record<string, unknown> = Object.fromEntries(
    Object.entries(value).flatMap(([k, v]) => {
      const clean = sanitized(v);
      return k && clean !== undefined ? [[k, clean]] : [];
    }),
  );
  return Object.keys(settings).length ? settings : undefined;
}

export function sameDependencies(names: readonly string[], expected: readonly string[]) {
  const entries = new Set(expected);
  return (
    entries.size === expected.length &&
    names.length === entries.size &&
    names.every((name) => entries.delete(name))
  );
}

export function providerReceipt(review: Save | Action) {
  const before = review.target?.provider;
  const save = 'settings' in review ? review.settings : undefined;
  const expected = save?.adapter.identifier ?? before!.identifier;
  const name = save?.name ?? before!.name;
  const credentials = save
    ? (before?.identifier === expected && before.credentialsConfigured && !save.clearCredentials) ||
      Object.entries(save.adapter.config).some(
        ([key, value]) => isSensitiveSettingKey(key) && typeof value === 'string' && !!value.trim(),
      )
    : before!.credentialsConfigured;
  const settings = save
    ? redactSettings((sanitized(save.adapter.config) ?? {}) as Record<string, unknown>)
    : before!.settings;
  const start = 'action' in review ? review.action === 'start' : review.settings.enabled !== false;
  const status = start ? 'starting' : before ? 'stopped' : 'pending';
  return providerDetailSchema.refine(
    (row) =>
      row.name === name &&
      row.identifier === expected &&
      row.baseline === (before?.baseline ?? false) &&
      row.credentialsConfigured === credentials &&
      (save ? row.revision !== before?.revision : row.revision === before?.revision) &&
      row.status === status &&
      !row.pendingStop &&
      !row.startupError &&
      sameDependencies(row.dependentInstances, before?.dependentInstances ?? []) &&
      sameSettings(row.settings, settings),
  );
}
