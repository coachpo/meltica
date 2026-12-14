import type {
  SourceConfirmation,
  SourceOffer,
  SourceRegistration,
  SourceReview,
  SourceSnapshot,
  SourceSubscription,
  StrategySource,
} from '@/lib/types';
import { beginReview, controlHeaders } from './control';
import { ApiError, confirmedOperation } from './errors';
import { requestJson } from './http';
import { readScript } from './script';
import {
  sourceReviewSchema,
  snapshotSchema,
  sourceSubscriptionSchema,
  strategySourceSchema,
  strategySourcesSchema,
  registrationSchema,
} from './source-schemas';

const root = '/strategies/sources';
const endpoint = (id: string) => {
  if (!/^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/i.test(id))
    throw new Error('strategy source not found');
  return root + '/' + id;
};
const unknown =
  'Source action not confirmed. Reload sources and check the registry before trying again.';
const mismatch = 'The source changed. Reload the snapshot and review it again.';

export function listSources(signal?: AbortSignal) {
  return requestJson({
    path: root,
    authenticatedRead: true,
    signal,
    schema: strategySourcesSchema,
  });
}
export async function readSource(id: string, signal?: AbortSignal) {
  const view = await requestJson({
    path: endpoint(id) + '/snapshot',
    authenticatedRead: true,
    signal,
    schema: snapshotSchema,
  });
  if (view.source.id !== id) throw new Error(mismatch);
  return view;
}
export function readSourceScript(
  id: string,
  commit: string,
  row: SourceOffer,
  signal?: AbortSignal,
) {
  return readScript(row.hash, {
    path: endpoint(id) + '/script',
    signal,
    searchParams: { commit, hash: row.hash, name: row.name },
  });
}

export async function addSource(input: SourceSubscription, beforeSend?: () => void) {
  const body = sourceSubscriptionSchema.parse(input);
  const headers = controlHeaders(await beginReview());
  return confirmedOperation(unknown, async () => {
    const result = await requestJson({
      beforeSend,
      path: root,
      method: 'POST',
      expectedStatus: 201,
      headers,
      body,
      schema: strategySourceSchema,
    });
    const url = body.repositoryUrl.replace(/^(\w+):\/\//, (value) => value.toLowerCase());
    const ref = body.ref || 'HEAD';
    if (
      result.repositoryUrl !== url ||
      result.syncRevision !== 0 ||
      result.ref !== (/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/i.test(ref) ? ref.toLowerCase() : ref)
    )
      throw new Error(mismatch);
    return result;
  });
}
export function sameSource(a: StrategySource, b: StrategySource) {
  return (
    a.id === b.id &&
    a.name === b.name &&
    a.syncedAt === b.syncedAt &&
    a.syncError === b.syncError &&
    a.repositoryUrl === b.repositoryUrl &&
    a.ref === b.ref &&
    a.commit === b.commit &&
    a.syncRevision === b.syncRevision
  );
}
export async function syncSource(source: StrategySource, beforeSend?: () => void) {
  const headers = controlHeaders(await beginReview());
  return confirmedOperation(unknown, async () => {
    const result = await requestJson({
      beforeSend,
      path: endpoint(source.id) + '/sync',
      expectedStatus: 200,
      method: 'POST',
      headers,
      body: { syncRevision: source.syncRevision },
      schema: strategySourceSchema,
      timeoutMs: 75000,
    });
    if (
      result.id !== source.id ||
      result.repositoryUrl !== source.repositoryUrl ||
      result.syncRevision !== source.syncRevision + 1 ||
      !result.commit ||
      result.syncError
    )
      throw new Error(mismatch);
    return result;
  });
}
export function removeSource(source: StrategySource, revision: string, beforeSend?: () => void) {
  const headers = controlHeaders(revision);
  return confirmedOperation(unknown, () =>
    requestJson({
      beforeSend,
      path: endpoint(source.id),
      method: 'DELETE',
      expectedStatus: 204,
      headers,
      searchParams: { syncRevision: source.syncRevision },
    }),
  );
}

export type ReviewedRegistration = { input: SourceRegistration; plan: SourceReview };
// A review must identify only selected names and bytes. A new name cannot
// silently acquire a different default, and an existing one cannot move
// merely because the source now advertises a different latest.
function matchesChanges(plan: SourceReview, selection: SourceOffer[], moves: string[]) {
  const claimed = new Set(selection.filter((row) => row.requiresClaim).map((row) => row.name));
  if (!plan.claims.every((name) => claimed.delete(name)) || claimed.size) return false;
  const changes = new Map<string, { hash: string; previous?: string; kept: boolean }>();
  const moving = new Set(moves);
  for (const row of selection) {
    for (const tag of row.aliases) {
      const previous = Object.hasOwn(row.aliasTargets, tag) ? row.aliasTargets[tag] : undefined;
      if (previous === row.hash) continue;
      const kept = !!previous && !(tag === 'latest' && moving.has(row.name));
      changes.set(row.name + ':' + tag, { hash: row.hash, previous, kept });
    }
  }
  const targets = new Map<string, string>();
  for (const [items, kept] of [
    [plan.aliases, false],
    [plan.kept, true],
  ] as const) {
    for (const item of items) {
      const alias = item.name + ':' + item.tag;
      const expected = changes.get(alias);
      if (
        !expected ||
        expected.hash !== item.hash ||
        expected.previous !== item.previous ||
        expected.kept !== kept
      )
        return false;
      changes.delete(alias);
      if (kept) continue;
      if (item.tag === 'latest') targets.set(item.name, item.hash);
      targets.set(alias, item.hash);
    }
  }
  return !changes.size && plan.affected.every((row) => row.nextHash === targets.get(row.selector));
}

export async function reviewSource(
  view: SourceSnapshot,
  selection: SourceOffer[],
  moveLatest: string[],
  beforeSend?: () => void,
): Promise<ReviewedRegistration> {
  const input = registrationSchema.parse({
    commit: view.source.commit,
    syncRevision: view.source.syncRevision,
    registryRevision: view.registryRevision,
    revisions: selection.map(({ name, hash }) => ({ name, hash })),
    moveLatest,
  });
  const revision = await beginReview();
  const plan = await requestJson({
    beforeSend,
    path: endpoint(view.source.id) + '/review',
    method: 'POST',
    headers: controlHeaders(revision),
    body: input,
    schema: sourceReviewSchema,
  });
  const expected = new Map(selection.map((row) => [row.hash, row]));
  const matches = plan.revisions.every((row) => {
    const selected = expected.get(row.hash);
    expected.delete(row.hash);
    return (
      selected &&
      row.name === selected.name &&
      row.contract === selected.contract &&
      row.added !== selected.registered &&
      (!row.added ||
        (row.tag === selected.tag &&
          row.origin.kind === 'git' &&
          row.origin.id === view.source.id &&
          row.origin.name === view.source.name &&
          row.origin.repositoryUrl === view.source.repositoryUrl &&
          row.origin.ref === view.source.ref &&
          row.origin.commit === input.commit))
    );
  });
  if (
    !sameSource(plan.source, view.source) ||
    plan.controlRevision !== revision ||
    plan.registryRevision !== input.registryRevision ||
    !matches ||
    expected.size ||
    !matchesChanges(plan, selection, moveLatest)
  )
    throw new ApiError(mismatch, { status: 409 });
  return { input, plan };
}

export function registerSource({ input, plan }: ReviewedRegistration, beforeSend?: () => void) {
  const body: SourceConfirmation = { ...input, key: plan.key };
  const headers = controlHeaders(plan.controlRevision);
  return confirmedOperation(unknown, async () => {
    const result = await requestJson({
      beforeSend,
      path: endpoint(plan.source.id) + '/register',
      expectedStatus: 200,
      method: 'POST',
      body,
      headers,
      schema: sourceReviewSchema,
      timeoutMs: 75000,
    });
    // Both sides use the same schema with deterministic property order.
    // Key equality alone is not evidence that the displayed result matches.
    if (JSON.stringify(result) !== JSON.stringify(plan)) throw new Error(mismatch);
    return result;
  });
}
