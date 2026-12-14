'use client';
import {
  isUnverifiedContext,
  transferReviewProblem,
  MissingOperationReceipt,
} from '@/lib/api/errors';
import { resourceLabel } from '@/lib/display';
import type { FromReview, ReviewedWrite } from '@/lib/api/control';

import { ProviderProgressError, type ProviderTarget } from '@/lib/api/provider-receipt';
import { queryOptions, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createProvider,
  deleteProvider,
  fetchAdapter,
  fetchAdapters,
  fetchProvider,
  fetchProviderBalances,
  fetchProviders,
  startProvider,
  stopProvider,
  updateProvider,
  type BalanceHistoryFilters,
} from '@/lib/api/providers';
import type {
  AdapterMetadata,
  BalanceHistoryResponse,
  ProviderDetail,
  ProviderRequest,
} from '@/lib/types';
import { invalidateRuntime, queryKeys } from './query-keys';
import { useApiNotifications } from './use-api-notifications';
import { useSnapshotStale, useInvalidated } from './use-clock';

function balanceHistoryFiltersKey(filters?: BalanceHistoryFilters) {
  if (!filters) {
    return undefined;
  }
  return {
    ...(filters.limit !== undefined ? { limit: filters.limit } : {}),
    ...(filters.asset ? { asset: filters.asset } : {}),
  } satisfies Record<string, unknown>;
}

// Order cached public reads by dispatch, not response time. A large
// catalog can arrive after a later summary has already observed a disconnect.
let readSequence = 0;
export const providerInventoryQuery = queryOptions({
  queryKey: queryKeys.providers(),
  queryFn: async () => ({ issued: ++readSequence, rows: await fetchProviders() }),
});

export function useProvidersQuery(enabled = true) {
  return useQuery({
    ...providerInventoryQuery,
    enabled,
    staleTime: 5_000,
    refetchInterval: (query) =>
      query.state.data?.rows.some((p) => p.status === 'starting') ? 2_000 : 10_000,
  });
}

export type ProviderInventory = ReturnType<typeof useProvidersQuery>;

export function useProviderInventoryStale(inventory: ProviderInventory) {
  return useSnapshotStale(inventory, 30_000, providerInventoryQuery.queryKey);
}

export function useProviderView(name: string | undefined, inventory: ProviderInventory) {
  const summary = inventory.data?.rows.find((row) => row.name === name);
  const stale = useProviderInventoryStale(inventory);
  // Only the summary needs to poll for execution readiness. Fetch rows
  // on a catalog generation or connection change, not on every heartbeat.
  const queryKey = queryKeys.provider(
    name,
    summary && {
      revision: summary.revision,
      instrumentRevision: summary.instrumentRevision,
      status: summary.status,
    },
  );
  const invalidated = useInvalidated(queryKey);
  const query = useQuery({
    queryKey,
    placeholderData: (previous) =>
      summary && previous?.item.name === summary.name && previous.item.revision === summary.revision
        ? previous
        : undefined,
    queryFn: async () => ({ issued: ++readSequence, item: await fetchProvider(name!) }),
    enabled: !!name && !inventory.isPending,
    staleTime: 5_000,
  });
  const detail = query.data?.item;
  if (
    !summary ||
    !detail ||
    stale ||
    invalidated ||
    query.error ||
    query.failureCount ||
    query.fetchStatus === 'paused' ||
    detail.revision !== summary.revision ||
    detail.identifier !== summary.identifier ||
    detail.instrumentRevision !== summary.instrumentRevision ||
    detail.status !== summary.status ||
    detail.credentialsConfigured !== summary.credentialsConfigured ||
    (summary.running && summary.instrumentCount !== detail.instrumentCount)
  ) {
    return { query, item: detail, verified: false };
  }
  // A detail read can observe a disconnect after the initial summary.
  // Use the last successful observation, without overwriting its cache.
  const item: ProviderDetail =
    inventory.data!.issued > query.data!.issued
      ? {
          ...summary,
          instruments: detail.instruments,
          adapter: detail.adapter,
          instrumentCount: detail.instrumentCount,
        }
      : detail;
  return { query, item, verified: true };
}

export function useAdaptersQuery(enabled = true) {
  return useQuery<AdapterMetadata[]>({
    queryKey: queryKeys.adapters(),
    queryFn: fetchAdapters,
    enabled,
    staleTime: 60_000,
  });
}

export function useAdapterQuery(identifier?: string, enabled = false) {
  const key = identifier ?? '__pending__';
  return useQuery<AdapterMetadata>({
    queryKey: queryKeys.adapter(key),
    queryFn: () => {
      if (!identifier) {
        throw new Error('Adapter identifier missing');
      }
      return fetchAdapter(identifier);
    },
    enabled: Boolean(identifier && enabled),
  });
}

export function useProviderBalancesQuery(
  name?: string,
  filters?: BalanceHistoryFilters,
  enabled = false,
) {
  const key = name ?? '__pending__';
  return useQuery<BalanceHistoryResponse>({
    queryKey: queryKeys.providerBalances(key, balanceHistoryFiltersKey(filters)),
    queryFn: () => {
      if (!name) {
        throw new Error('Provider name missing');
      }
      return fetchProviderBalances(name, filters);
    },
    enabled: Boolean(name && enabled),
  });
}

function needsReceiptReview(error: unknown) {
  return (
    isUnverifiedContext(error) ||
    !!transferReviewProblem(error) ||
    error instanceof MissingOperationReceipt ||
    error instanceof ProviderProgressError
  );
}

export function useCreateProviderMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<ProviderDetail, unknown, { payload: ProviderRequest } & FromReview>({
    onSettled: () => invalidateRuntime(queryClient),
    gcTime: 0,
    mutationFn: ({ payload, beforeSend }) => createProvider(payload, beforeSend),
    onSuccess: (provider) => {
      notifySuccess({
        title: 'Provider created',
        description: resourceLabel(provider.name),
      });
    },
    onError: (error) => {
      if (needsReceiptReview(error)) return;
      notifyError({
        title: 'Create failed',
        error,
        fallbackMessage: 'Unable to create provider.',
      });
    },
  });
}

export function useUpdateProviderMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<
    ProviderDetail,
    unknown,
    FromReview & {
      target: ProviderTarget;
      payload: ProviderRequest;
      revision: string;
      transferReview?: string;
    }
  >({
    onSettled: () => invalidateRuntime(queryClient),
    gcTime: 0,
    mutationFn: ({ target, payload, revision, transferReview, beforeSend }) =>
      updateProvider(target, payload, revision, transferReview, beforeSend),
    onSuccess: (provider) => {
      notifySuccess({
        title: 'Provider updated',
        description: resourceLabel(provider.name),
      });
    },
    onError: (error) => {
      if (needsReceiptReview(error)) return;
      notifyError({
        title: 'Update failed',
        error,
        fallbackMessage: 'Unable to update provider.',
      });
    },
  });
}

export function useDeleteProviderMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<void, unknown, ReviewedWrite<ProviderTarget> & { transferReview?: string }>({
    onSettled: () => invalidateRuntime(queryClient),
    mutationFn: ({ input, revision, transferReview, beforeSend }) =>
      deleteProvider(input.provider.name, revision, transferReview, beforeSend),
    onSuccess: (
      _,
      {
        input: {
          provider: { name },
        },
      },
    ) => {
      notifySuccess({
        title: 'Provider deleted',
        description: resourceLabel(name),
      });
    },
    onError: (error) => {
      if (needsReceiptReview(error)) return;
      notifyError({
        title: 'Delete failed',
        error,
        fallbackMessage: 'Unable to delete provider.',
      });
    },
  });
}

export function useStartProviderMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<ProviderDetail, unknown, ReviewedWrite<ProviderTarget>>({
    onSettled: () => invalidateRuntime(queryClient),
    mutationFn: ({ input, revision, beforeSend }) => startProvider(input, revision, beforeSend),
    onSuccess: (provider) => {
      notifySuccess({
        title: 'Provider start requested',
        description: resourceLabel(provider.name),
      });
    },
    onError: (error) => {
      if (needsReceiptReview(error)) return;
      notifyError({
        title: 'Start failed',
        error,
        fallbackMessage: 'Unable to start provider.',
      });
    },
  });
}

export function useStopProviderMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<ProviderDetail, unknown, ReviewedWrite<ProviderTarget>>({
    onSettled: () => invalidateRuntime(queryClient),
    mutationFn: ({ input, revision, beforeSend }) => stopProvider(input, revision, beforeSend),
    onSuccess: (provider) => {
      notifySuccess({
        title: 'Provider stopped',
        description: resourceLabel(provider.name),
      });
    },
    onError: (error) => {
      if (needsReceiptReview(error)) return;
      notifyError({
        title: 'Stop failed',
        error,
        fallbackMessage: 'Unable to stop provider.',
      });
    },
  });
}
