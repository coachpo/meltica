'use client';
import { resourceLabel } from '@/lib/display';
import type { ReviewedWrite } from '@/lib/api/control';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createInstance,
  deleteInstance,
  fetchInstance,
  fetchInstanceExecutions,
  fetchInstanceOrders,
  fetchInstances,
  startInstance,
  stopInstance,
  updateInstance,
  type ExecutionHistoryFilters,
  type OrderHistoryFilters,
} from '@/lib/api/instances';
import { fetchProviderBalances } from '@/lib/api/providers';
import { MissingOperationReceipt, isUnverifiedContext } from '@/lib/api/errors';
import type {
  BalanceRecord,
  ExecutionHistoryResponse,
  InstanceActionResponse,
  InstanceSnapshotResponse,
  InstanceSpec,
  InstanceSummary,
  OrderHistoryResponse,
} from '@/lib/types';
import { invalidateRuntime, queryKeys } from './query-keys';
import { useApiNotifications } from './use-api-notifications';

export function useInstancesQuery(enabled = true) {
  return useQuery<InstanceSummary[]>({
    queryKey: queryKeys.instances(),
    queryFn: fetchInstances,
    enabled,
    staleTime: 5_000,
    refetchInterval: 5_000,
  });
}

export function useInstanceQuery(id?: string, enabled = false) {
  const key = id ?? '__pending__';
  return useQuery<InstanceSnapshotResponse>({
    queryKey: queryKeys.instance(key),
    queryFn: () => {
      if (!id) {
        throw new Error('Instance identifier missing');
      }
      return fetchInstance(id);
    },
    enabled: Boolean(id && enabled),
    refetchInterval: 5_000,
  });
}

export function useInstanceOrdersQuery(id: string, filters: OrderHistoryFilters) {
  return useQuery<OrderHistoryResponse>({
    queryKey: queryKeys.instanceOrders(id, { ...filters, state: filters.state?.slice().sort() }),
    queryFn: () => fetchInstanceOrders(id, filters),
    refetchInterval: 5000,
  });
}

export function useInstanceExecutionsQuery(id: string, filters: ExecutionHistoryFilters) {
  return useQuery<ExecutionHistoryResponse>({
    queryKey: queryKeys.instanceExecutions(id, filters),
    queryFn: () => fetchInstanceExecutions(id, filters),
    refetchInterval: 5000,
  });
}

export function useCreateInstanceMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<InstanceSnapshotResponse, unknown, ReviewedWrite<InstanceSpec>>({
    onSettled: () => invalidateRuntime(queryClient),
    mutationFn: ({ input, revision, beforeSend }) => createInstance(input, revision, beforeSend),
    onSuccess: (instance) => {
      notifySuccess({
        title: 'Instance created',
        description: resourceLabel(instance.id),
      });
    },
    onError: (error) => {
      if (error instanceof MissingOperationReceipt || isUnverifiedContext(error)) return;
      notifyError({
        title: 'Create failed',
        error,
        fallbackMessage: 'Unable to create strategy instance.',
      });
    },
  });
}

export function useUpdateInstanceMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<
    InstanceSnapshotResponse,
    unknown,
    ReviewedWrite<InstanceSpec> & { before: InstanceSnapshotResponse }
  >({
    onSettled: () => invalidateRuntime(queryClient),
    mutationFn: ({ before, input, revision, beforeSend }) =>
      updateInstance(before, input, revision, beforeSend),
    onSuccess: (instance) => {
      notifySuccess({
        title: instance.running ? 'Instance updated' : 'Updated · awaiting start',
        description: resourceLabel(instance.id),
      });
    },
    onError: (error) => {
      if (error instanceof MissingOperationReceipt || isUnverifiedContext(error)) return;
      notifyError({
        title: 'Update failed',
        error,
        fallbackMessage: 'Unable to update strategy instance.',
      });
    },
  });
}

export function useDeleteInstanceMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<void, unknown, ReviewedWrite<string>>({
    onSettled: () => invalidateRuntime(queryClient),
    mutationFn: ({ input, revision, beforeSend }) => deleteInstance(input, revision, beforeSend),
    onSuccess: (_, { input: identifier }) => {
      notifySuccess({
        title: 'Instance deleted',
        description: resourceLabel(identifier),
      });
    },
    onError: (error) => {
      if (error instanceof MissingOperationReceipt || isUnverifiedContext(error)) return;
      notifyError({
        title: 'Delete failed',
        error,
        fallbackMessage: 'Unable to delete strategy instance.',
      });
    },
  });
}

export function useStartInstanceMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<InstanceActionResponse, unknown, ReviewedWrite<string>>({
    onSettled: () => invalidateRuntime(queryClient),
    mutationFn: ({ input, revision, beforeSend }) => startInstance(input, revision, beforeSend),
    onSuccess: (response) => {
      notifySuccess({
        title: 'Instance started',
        description: resourceLabel(response.id),
      });
    },
    onError: (error) => {
      if (error instanceof MissingOperationReceipt || isUnverifiedContext(error)) return;
      notifyError({
        title: 'Start failed',
        error,
        fallbackMessage: 'Unable to start strategy instance.',
      });
    },
  });
}

export function useStopInstanceMutation() {
  const queryClient = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<InstanceActionResponse, unknown, ReviewedWrite<string>>({
    onSettled: () => invalidateRuntime(queryClient),
    mutationFn: ({ input, revision, beforeSend }) => stopInstance(input, revision, beforeSend),
    onSuccess: (response) => {
      notifySuccess({
        title: 'Instance stopped',
        description: resourceLabel(response.id),
      });
    },
    onError: (error) => {
      if (error instanceof MissingOperationReceipt || isUnverifiedContext(error)) return;
      notifyError({
        title: 'Stop failed',
        error,
        fallbackMessage: 'Unable to stop strategy instance.',
      });
    },
  });
}

type InstanceBalancesResult = {
  balances: BalanceRecord[];
  count: number;
  unavailable: string[];
};

export function useInstanceBalancesQuery(providers?: string[], limit = 50, enabled = false) {
  const names = [...new Set(providers)].sort();
  return useQuery<InstanceBalancesResult>({
    queryKey: queryKeys.instanceBalances(names, limit),
    enabled: enabled && names.length > 0,
    queryFn: async () => {
      const responses = await Promise.allSettled(
        names.map((provider) => fetchProviderBalances(provider, { limit })),
      );
      const unavailable = names.filter((_, index) => responses[index].status === 'rejected');
      if (unavailable.length === names.length && responses[0].status === 'rejected')
        throw responses[0].reason;
      const balances = responses
        .flatMap((res) => (res.status === 'fulfilled' ? res.value.balances : []))
        .sort((a, b) => b.snapshotAt - a.snapshotAt);
      return { balances, count: balances.length, unavailable };
    },
  });
}
