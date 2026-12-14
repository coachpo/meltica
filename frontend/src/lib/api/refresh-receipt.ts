import type { RefreshEffects, StrategyRefreshResult } from '@/lib/types';
import { ApiError, confirmedOperation, PartialOperationReceipt } from './errors';
import { refreshEffectsSchema } from './schemas';

export class IncompleteRefresh extends PartialOperationReceipt {
  constructor(
    readonly effects: RefreshEffects,
    cause: ApiError,
  ) {
    super(cause.message, { status: 409, payload: cause.payload, cause });
    this.name = 'IncompleteRefresh';
  }
}

function identity(row: StrategyRefreshResult) {
  return row.reason === 'unmatched' ? 'selector:' + row.selector : 'instance:' + row.instances[0];
}

// Compare by identity, not by position. Several selectors can refer to the
// same instance and matching instances can share both the old and new hash.
export function matchesReview(
  expected: readonly StrategyRefreshResult[],
  results: StrategyRefreshResult[],
  issues: RefreshEffects['issues'] = [],
) {
  if (expected.length !== results.length + issues.length) return false;
  const pending = new Map(expected.map((item) => [identity(item), item]));
  for (const actual of results) {
    const key = identity(actual);
    const item = pending.get(key);
    if (!item || item.reason !== actual.reason || item.selector !== actual.selector) return false;
    if (
      actual.reason !== 'unmatched' &&
      item.reason !== 'unmatched' &&
      (item.strategy !== actual.strategy ||
        item.previousHash !== actual.previousHash ||
        item.hash !== actual.hash)
    )
      return false;
    pending.delete(key);
  }
  for (const issue of issues) {
    const key = 'instance:' + issue.instance;
    const item = pending.get(key);
    if (
      !item ||
      item.reason === 'unmatched' ||
      issue.selector !== item.selector ||
      issue.previousHash !== item.previousHash
    )
      return false;
    if (issue.stage === 'stop' && item.reason !== 'retired') return false;
    if (
      (issue.stage === 'configuration' || issue.stage === 'replace') &&
      item.reason !== 'refreshed'
    )
      return false;
    pending.delete(key);
  }
  return pending.size === 0;
}

export function checkedRefresh<T>(
  message: string,
  tagAssigned: boolean,
  reviewed: readonly StrategyRefreshResult[],
  send: () => Promise<T>,
) {
  return confirmedOperation(message, async () => {
    try {
      return await send();
    } catch (error) {
      if (
        !(error instanceof ApiError) ||
        error.status !== 409 ||
        error.payload?.error !== 'refresh_incomplete'
      )
        throw error;
      const parsed = refreshEffectsSchema.safeParse(error.payload.details);
      if (
        !parsed.success ||
        parsed.data.tagAssigned !== tagAssigned ||
        !matchesReview(reviewed, parsed.data.results, parsed.data.issues)
      ) {
        throw new Error('Invalid partial refresh receipt');
      }
      throw new IncompleteRefresh(parsed.data, error);
    }
  });
}
