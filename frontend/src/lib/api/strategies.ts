import { checkedRefresh, matchesReview } from './refresh-receipt';
import { ApiError, confirmedOperation } from './errors';
import { controlHeaders } from './control';
import type {
  CleanupReceipt,
  SourceSelection,
  Strategy,
  StrategyModuleOperationResponse,
  StrategyModulePayload,
  StrategyModuleSummary,
  StrategyModuleUsageResponse,
  StrategyModulesResponse,
  StrategyRefreshRequest,
  StrategyRefreshResponse,
  StrategyRefreshResult,
  StrategyRegistryExport,
  StrategyTagMutationResponse,
  StrategyTagAssignmentRequest,
} from '@/lib/types';
import {
  cleanupReceiptSchema,
  strategyListSchema,
  strategyModuleOperationResponseSchema,
  strategyModuleSummarySchema,
  strategyModuleUsageResponseSchema,
  strategyModulesResponseSchema,
  strategyRegistryExportSchema,
  strategySchema,
  strategyRefreshResponseSchema,
  strategyTagMutationResponseSchema,
} from './schemas';
import { requestJson } from './http';
import { readScript } from './script';
import { revisionSelector } from '../strategy-selector';

export interface StrategyModulesFilters {
  strategy?: string;
  hash?: string;
  limit?: number;
  offset?: number;
}

export interface StrategyModuleUsageFilters {
  limit?: number;
  offset?: number;
  includeStopped?: boolean;
}

export async function fetchStrategies(): Promise<Strategy[]> {
  const data = await requestJson({
    path: '/strategies',
    schema: strategyListSchema,
  });
  return data.strategies;
}

export async function fetchStrategy(name: string): Promise<Strategy> {
  return requestJson({
    path: `/strategies/catalog/${encodeURIComponent(name)}`,
    schema: strategySchema,
  });
}

export async function fetchStrategyModules(
  filters?: StrategyModulesFilters,
): Promise<StrategyModulesResponse> {
  const searchParams = filters
    ? {
        ...(filters.strategy ? { strategy: filters.strategy } : {}),
        ...(filters.hash ? { hash: filters.hash } : {}),
        ...(filters.limit !== undefined ? { limit: filters.limit } : {}),
        ...(filters.offset !== undefined ? { offset: filters.offset } : {}),
      }
    : undefined;
  return requestJson({
    path: '/strategies/modules',
    searchParams,
    schema: strategyModulesResponseSchema,
  });
}

export async function fetchStrategyModule(
  identifier: string,
  authenticatedRead = false,
): Promise<StrategyModuleSummary> {
  return requestJson({
    path: `/strategies/modules/${encodeURIComponent(identifier)}`,
    authenticatedRead,
    schema: strategyModuleSummarySchema,
  });
}

export async function fetchStrategyModuleUsage(
  selector: string,
  filters?: StrategyModuleUsageFilters,
  signal?: AbortSignal,
): Promise<StrategyModuleUsageResponse> {
  const searchParams = filters
    ? {
        ...(filters.limit !== undefined ? { limit: filters.limit } : {}),
        ...(filters.offset !== undefined ? { offset: filters.offset } : {}),
        ...(filters.includeStopped !== undefined ? { includeStopped: filters.includeStopped } : {}),
      }
    : undefined;
  return requestJson({
    path: `/strategies/modules/${encodeURIComponent(selector)}/usage`,
    searchParams,
    signal,
    schema: strategyModuleUsageResponseSchema,
  });
}

export function fetchStrategyModuleSource(pin: SourceSelection, signal?: AbortSignal) {
  return readScript(pin.hash, {
    path: `/strategies/modules/${encodeURIComponent(revisionSelector(pin))}/source`,
    signal,
  });
}

export interface UploadInput extends StrategyModulePayload {
  identifier?: string;
}

export async function uploadModule(
  { identifier, ...payload }: UploadInput,
  step: { preview: true } | { review: string },
  beforeSend?: () => void,
): Promise<StrategyModuleOperationResponse> {
  const execute = async () => {
    const data = await requestJson({
      beforeSend,
      path: identifier
        ? `/strategies/modules/${encodeURIComponent(identifier)}`
        : '/strategies/modules',
      method: identifier ? 'PUT' : 'POST',
      searchParams: step,
      body: payload,
      schema: strategyModuleOperationResponseSchema,
    });
    if ('preview' in step !== (data.status === 'validated'))
      throw new Error('Unexpected registry response. Check the registry before retrying.');
    return data;
  };
  return 'preview' in step
    ? execute()
    : confirmedOperation(
        'The gateway did not confirm the registered revision. Check the registry before trying again.',
        execute,
      );
}

export class IncompleteCleanup extends ApiError {
  constructor(
    readonly removal: CleanupReceipt['details'],
    cause: ApiError,
  ) {
    super(cause.message, { status: 409, payload: cause.payload, cause });
    this.name = 'IncompleteCleanup';
  }
}

export async function deleteStrategyModule(
  identifier: string,
  revision: string,
  reviewedHashes: readonly string[],
  beforeSend?: () => void,
): Promise<void> {
  const headers = controlHeaders(revision);
  return confirmedOperation(
    'Removal not confirmed. Check the registry and instance pins before a new review.',
    async () => {
      try {
        await requestJson({
          beforeSend,
          headers,
          path: `/strategies/modules/${encodeURIComponent(identifier)}`,
          method: 'DELETE',
          expectedStatus: 204,
        });
      } catch (error) {
        if (!(error instanceof ApiError) || error.payload?.error !== 'revision_cleanup_incomplete')
          throw error;
        const receipt = cleanupReceiptSchema.safeParse(error.payload);
        const reviewed = new Set(reviewedHashes);
        if (
          error.status !== 409 ||
          !receipt.success ||
          receipt.data.details.selector !== identifier ||
          !receipt.data.details.remainingHashes.every((hash) => reviewed.has(hash))
        )
          throw new Error('Invalid removal receipt');
        throw new IncompleteCleanup(receipt.data.details, error);
      }
    },
  );
}

export interface DeleteStrategyTagOptions {
  allowOrphan?: boolean;
}

export interface TagReview {
  previousHash: string;
  outcomes: StrategyRefreshResult[];
}

export async function assignStrategyTag(
  strategy: string,
  tag: string,
  payload: StrategyTagAssignmentRequest,
  revision: string,
  review: TagReview,
  beforeSend?: () => void,
): Promise<StrategyTagMutationResponse> {
  const headers = controlHeaders(revision);
  return checkedRefresh(
    'Tag change not confirmed. Check the alias and instance pins before a new review.',
    true,
    review.outcomes,
    () =>
      requestJson({
        beforeSend,
        headers,
        path: `/strategies/modules/${encodeURIComponent(strategy)}/tags/${encodeURIComponent(tag)}`,
        method: 'PUT',
        body: payload,
        expectedStatus: 200,
        schema: strategyTagMutationResponseSchema.refine(
          (row) =>
            row.status === 'tag_assigned' &&
            row.tag === tag &&
            row.strategy === strategy &&
            row.hash === payload.hash &&
            row.previousHash === review.previousHash &&
            row.refresh === (payload.refresh ?? true),
        ),
      }),
  );
}

export async function deleteStrategyTag(
  strategy: string,
  tag: string,
  options: DeleteStrategyTagOptions | undefined,
  revision: string,
  hash: string,
  beforeSend?: () => void,
): Promise<StrategyTagMutationResponse> {
  const searchParams = options?.allowOrphan ? { allowOrphan: true } : undefined;
  const headers = controlHeaders(revision);
  return confirmedOperation(
    'Tag removal not confirmed. Check the registry before a new review.',
    () =>
      requestJson({
        beforeSend,
        headers,
        path: `/strategies/modules/${encodeURIComponent(strategy)}/tags/${encodeURIComponent(tag)}`,
        method: 'DELETE',
        searchParams,
        expectedStatus: 200,
        schema: strategyTagMutationResponseSchema.refine(
          (row) =>
            row.status === 'tag_deleted' &&
            row.tag === tag &&
            row.strategy === strategy &&
            row.hash === hash &&
            row.allowOrphan === !!options?.allowOrphan,
        ),
      }),
  );
}

export async function refreshStrategyCatalog(
  payload: StrategyRefreshRequest,
  revision: string,
  reviewed: readonly StrategyRefreshResult[],
  beforeSend?: () => void,
): Promise<StrategyRefreshResponse> {
  const headers = controlHeaders(revision);
  const scope =
    payload.strategies?.length || payload.hashes?.length ? 'partial_refresh' : 'refreshed';
  return checkedRefresh(
    'Refresh not confirmed. Check loaded revisions and instance pins before reviewing again.',
    false,
    reviewed,
    () =>
      requestJson({
        beforeSend,
        headers,
        path: '/strategies/refresh',
        method: 'POST',
        body: payload,
        expectedStatus: 200,
        schema: strategyRefreshResponseSchema.refine(
          (receipt) => receipt.status === scope && matchesReview(reviewed, receipt.results),
        ),
      }),
  );
}

export async function exportStrategyRegistry(): Promise<StrategyRegistryExport> {
  return requestJson({
    path: '/strategies/registry',
    schema: strategyRegistryExportSchema,
  });
}
