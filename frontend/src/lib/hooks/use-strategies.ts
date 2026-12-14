'use client';
import { resourceLabel } from '@/lib/display';
import { revisionSelector } from '@/lib/strategy-selector';
import type { FromReview, ReviewedWrite } from '@/lib/api/control';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  IncompleteCleanup,
  assignStrategyTag,
  uploadModule,
  type UploadInput,
  type TagReview,
  deleteStrategyModule,
  deleteStrategyTag,
  exportStrategyRegistry,
  fetchStrategies,
  fetchStrategy,
  fetchStrategyModule,
  fetchStrategyModuleSource,
  fetchStrategyModules,
  fetchStrategyModuleUsage,
  refreshStrategyCatalog,
  type StrategyModuleUsageFilters,
  type StrategyModulesFilters,
} from '@/lib/api/strategies';
import type {
  SourceSelection,
  Strategy,
  StrategyModuleOperationResponse,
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
  StrategyValidationError,
  isRegistryUnavailableError,
  isSelectorNotRegisteredError,
  MissingOperationReceipt,
} from '@/lib/api/errors';
import { invalidateRuntime, queryKeys } from './query-keys';
import { IncompleteRefresh } from '@/lib/api/refresh-receipt';
import { useApiNotifications } from './use-api-notifications';

function strategyModulesFiltersKey(filters?: StrategyModulesFilters) {
  if (!filters) {
    return undefined;
  }
  return {
    ...(filters.strategy ? { strategy: filters.strategy } : {}),
    ...(filters.hash ? { hash: filters.hash } : {}),
    ...(filters.limit !== undefined ? { limit: filters.limit } : {}),
    ...(filters.offset !== undefined ? { offset: filters.offset } : {}),
  } satisfies Record<string, unknown>;
}

export function useStrategiesQuery(enabled = true) {
  return useQuery<Strategy[]>({
    queryKey: queryKeys.strategies(),
    queryFn: fetchStrategies,
    enabled,
    staleTime: 60_000,
  });
}

export function useStrategyQuery(name?: string, enabled = false) {
  const key = name ?? '__pending__';
  return useQuery<Strategy>({
    queryKey: queryKeys.strategy(key),
    queryFn: () => {
      if (!name) {
        throw new Error('Strategy name missing');
      }
      return fetchStrategy(name);
    },
    enabled: Boolean(name && enabled),
    staleTime: 60_000,
  });
}

export function useStrategyModulesQuery(filters?: StrategyModulesFilters, enabled = true) {
  return useQuery<StrategyModulesResponse>({
    queryKey: queryKeys.strategyModules(strategyModulesFiltersKey(filters)),
    queryFn: () => fetchStrategyModules(filters),
    enabled,
    staleTime: 15_000,
  });
}

export function useStrategyModuleQuery(
  identifier?: string,
  enabled = false,
  authenticatedRead = false,
) {
  const key = identifier ?? '__pending__';
  return useQuery<StrategyModuleSummary>({
    queryKey: authenticatedRead ? queryKeys.privateModule(key) : queryKeys.strategyModule(key),
    ...(authenticatedRead ? { gcTime: 0 } : {}),
    queryFn: () => {
      if (!identifier) {
        throw new Error('Strategy module identifier missing');
      }
      return fetchStrategyModule(identifier, authenticatedRead);
    },
    enabled: Boolean(identifier && enabled),
    staleTime: 15_000,
  });
}

export function useStrategyModuleUsageQuery(
  selector?: string,
  filters?: StrategyModuleUsageFilters,
  enabled = false,
) {
  const key = selector ?? '__pending__';
  return useQuery<StrategyModuleUsageResponse>({
    queryKey: queryKeys.strategyModuleUsage(key, filters),
    gcTime: 0,
    queryFn: ({ signal }) => {
      if (!selector) {
        throw new Error('Strategy module selector missing');
      }
      return fetchStrategyModuleUsage(selector, filters, signal);
    },
    enabled: Boolean(selector && enabled),
  });
}

export function useStrategyModuleSourceQuery(pin: SourceSelection, enabled: boolean) {
  return useQuery<string>({
    queryKey: queryKeys.strategyModuleSource(revisionSelector(pin)),
    gcTime: 0,
    queryFn: ({ signal }) => fetchStrategyModuleSource(pin, signal),
    enabled,
  });
}

export function useExportStrategyRegistryQuery(enabled = false) {
  return useQuery<StrategyRegistryExport>({
    queryKey: queryKeys.strategyRegistry(),
    queryFn: exportStrategyRegistry,
    enabled,
  });
}

const REGISTRY_UNAVAILABLE_MESSAGE =
  'The gateway cannot read the strategy registry. Verify registry.json before retrying.';
const SELECTOR_NOT_REGISTERED_MESSAGE =
  'The selector is not registered. Check the version and refresh the catalog.';

function describeStrategyError(
  error: unknown,
  options: { includeSelector?: boolean } = {},
): string | null {
  if (isRegistryUnavailableError(error)) {
    return REGISTRY_UNAVAILABLE_MESSAGE;
  }
  if (options.includeSelector !== false && isSelectorNotRegisteredError(error)) {
    return SELECTOR_NOT_REGISTERED_MESSAGE;
  }
  return null;
}

export function usePreviewModuleMutation() {
  const { notifyError } = useApiNotifications();
  return useMutation({
    mutationFn: (input: UploadInput) => uploadModule(input, { preview: true }),
    onError: (error) => {
      if (!(error instanceof StrategyValidationError))
        notifyError({ title: 'Preview failed', error });
    },
  });
}

export function useStageModuleMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();
  return useMutation<
    StrategyModuleOperationResponse,
    unknown,
    FromReview & UploadInput & { review: string }
  >({
    mutationFn: ({ review, beforeSend, ...input }) => uploadModule(input, { review }, beforeSend),
    onSettled: () => invalidateRuntime(queryClient),
    onSuccess: (response) =>
      notifySuccess({
        title: 'Revision staged',
        description: ({ t }) =>
          t('Refresh to load {name}.', { name: resourceLabel(response.module.name) }),
      }),
    onError: (error) => notifyError({ title: 'Stage failed', error }),
  });
}

export function useDeleteStrategyModuleMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<void, unknown, ReviewedWrite<string> & { reviewedHashes: string[] }>({
    onSettled: () => invalidateRuntime(queryClient),
    mutationFn: ({ input, revision, reviewedHashes, beforeSend }) =>
      deleteStrategyModule(input, revision, reviewedHashes, beforeSend),
    onSuccess: () => {
      notifySuccess({
        title: 'Module removed',
        description: ({ t }) => t('Removed the registry entry and the corresponding source.'),
      });
    },
    onError: (error) => {
      if (error instanceof IncompleteCleanup) return;
      notifyError({
        title: error instanceof MissingOperationReceipt ? 'Action not confirmed' : 'Delete failed',
        error,
        description: describeStrategyError(error) ?? undefined,
        fallbackMessage: 'Unable to delete strategy module.',
      });
    },
  });
}

export function useRefreshStrategiesMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<
    StrategyRefreshResponse,
    unknown,
    ReviewedWrite<StrategyRefreshRequest> & { reviewed: StrategyRefreshResult[] }
  >({
    onSettled: () => invalidateRuntime(queryClient),
    mutationFn: ({ input, revision, reviewed, beforeSend }) =>
      refreshStrategyCatalog(input, revision, reviewed, beforeSend),
    onSuccess: (response) => {
      const refreshed = response.results.filter((item) => item.reason === 'refreshed').length;
      notifySuccess({
        title: 'Runtime refreshed',
        description: ({ t }) => t('Updated {count} instance pins.', { count: refreshed }),
      });
    },
    onError: (error) => {
      notifyError({
        title:
          error instanceof IncompleteRefresh
            ? 'Review instance outcomes'
            : error instanceof MissingOperationReceipt
              ? 'Action not confirmed'
              : 'Refresh failed',
        error,
        description: describeStrategyError(error, { includeSelector: false }) ?? undefined,
        fallbackMessage: 'Unable to refresh strategies.',
      });
    },
  });
}

export function useAssignStrategyTagMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<
    StrategyTagMutationResponse,
    unknown,
    FromReview & {
      revision: string;
      strategy: string;
      tag: string;
      change: StrategyTagAssignmentRequest;
      review: TagReview;
    }
  >({
    onSettled: () => invalidateRuntime(queryClient),
    mutationFn: ({ revision, strategy, tag, change, review, beforeSend }) =>
      assignStrategyTag(strategy, tag, change, revision, review, beforeSend),
    onSuccess: (response) => {
      notifySuccess({
        title: 'Tag updated',
        description: ({ t }) =>
          t('{tag} now points to {hash}.', {
            tag: resourceLabel(response.tag),
            hash: response.hash,
          }),
      });
    },
    onError: (error) => {
      notifyError({
        title:
          error instanceof IncompleteRefresh
            ? 'Review instance outcomes'
            : error instanceof MissingOperationReceipt
              ? 'Action not confirmed'
              : 'Check tag and instance pins',
        error,
        description: describeStrategyError(error) ?? undefined,
        fallbackMessage: 'Unable to update tag.',
      });
    },
  });
}

export function useDeleteStrategyTagMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<
    StrategyTagMutationResponse,
    unknown,
    FromReview & {
      revision: string;
      strategy: string;
      tag: string;
      hash: string;
      allowOrphan?: boolean;
    }
  >({
    onSettled: () => invalidateRuntime(queryClient),
    mutationFn: ({ revision, strategy, tag, allowOrphan, hash, beforeSend }) =>
      deleteStrategyTag(
        strategy,
        tag,
        allowOrphan ? { allowOrphan } : undefined,
        revision,
        hash,
        beforeSend,
      ),
    onSuccess: (response) => {
      notifySuccess({
        title: 'Tag removed',
        description: ({ t }) => t('Removed tag {tag}.', { tag: resourceLabel(response.tag) }),
      });
    },
    onError: (error) => {
      notifyError({
        title:
          error instanceof MissingOperationReceipt ? 'Action not confirmed' : 'Tag removal failed',
        error,
        description: describeStrategyError(error) ?? undefined,
        fallbackMessage: 'Unable to delete tag.',
      });
    },
  });
}
