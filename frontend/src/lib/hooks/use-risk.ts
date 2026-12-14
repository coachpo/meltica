'use client';
import { useEffect } from 'react';
import { useExpired, useSnapshotStale } from './use-clock';
import type { FromReview, ReviewedWrite } from '@/lib/api/control';

import { MissingOperationReceipt, isUnverifiedContext } from '@/lib/api/errors';
import {
  useIsMutating,
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient,
} from '@tanstack/react-query';
import {
  haltOrders,
  resumeOrders,
  reconcileOrders,
  fetchRiskLimits,
  updateRiskLimits,
} from '@/lib/api/risk';
import type { RiskConfig, RiskSnapshot, RiskUpdateResponse } from '@/lib/types';
import { queryKeys, invalidateRuntime } from './query-keys';
import { useApiNotifications } from './use-api-notifications';

const gateLifetime = 30_000;

export function useRiskLimitsQuery(enabled = true) {
  return useQuery<RiskSnapshot>({
    queryKey: queryKeys.riskLimits(),
    queryFn: ({ signal }) => fetchRiskLimits(signal),
    enabled,
    staleTime: gateLifetime,
    refetchOnMount: 'always',
    refetchOnWindowFocus: 'always',
    refetchOnReconnect: 'always',
    refetchInterval: 10_000,
  });
}

// A local deadline can invalidate a displayed cooldown, never reopen
// the gate. Read once at that boundary, even between polling intervals.
export function useRiskStale(query: ReturnType<typeof useRiskLimitsQuery>) {
  const until = query.data?.state.cooldownUntil;
  const ended = useExpired(until ? Date.parse(until) : 0, 0);
  const stale = useSnapshotStale(query, gateLifetime, queryKeys.riskLimits());
  const writing = useIsMutating({ mutationKey: queryKeys.riskLimits() });
  const { refetch } = query;
  useEffect(() => {
    if (ended) void refetch({ cancelRefetch: false });
  }, [ended, until, refetch]);
  // A mutation invalidates this key even when no risk view is mounted.
  // Normal polling alone is not evidence that the prior read is wrong.
  return stale || ended || writing > 0 || (!!query.data && query.isStale);
}

// A late write receipt cannot replace a newer snapshot. A stop receipt
// also has no configuration. Read the complete state after either outcome.
async function recheck(client: QueryClient) {
  const queryKey = queryKeys.riskLimits();
  await client.cancelQueries({ queryKey, exact: true });
  // Do not trap an operator in a busy dialog while the read is slow.
  void client.invalidateQueries({ queryKey, exact: true });
}

export function useUpdateRiskLimitsMutation() {
  const client = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();

  return useMutation<RiskUpdateResponse, unknown, ReviewedWrite<RiskConfig>>({
    mutationKey: queryKeys.riskLimits(),
    mutationFn: ({ input, revision, beforeSend }) => updateRiskLimits(input, revision, beforeSend),
    onSuccess: () =>
      notifySuccess({
        title: 'Risk limits applied',
        description: ({ t }) => t('The current gateway accepted your changes.'),
      }),
    onError: (error) => {
      if (error instanceof MissingOperationReceipt || isUnverifiedContext(error)) return;
      notifyError({
        title: 'Save failed',
        error,
        fallbackMessage: 'Unable to update risk limits.',
      });
    },
    onSettled: async () => {
      await Promise.all([
        recheck(client),
        client.invalidateQueries({ queryKey: queryKeys.contextBackup() }),
      ]);
    },
  });
}

// A gate action can finish while this tab loses connectivity. Refresh
// authoritative state on either outcome; never queue or replay a write.
export function useOrderGate() {
  const client = useQueryClient();
  return useMutation({
    mutationKey: queryKeys.riskLimits(),
    mutationFn: (
      action:
        | { kind: 'halt' }
        | (FromReview & { kind: 'resume'; revision: string; controlRevision: string }),
    ) =>
      action.kind === 'halt'
        ? haltOrders(client.getQueryData<RiskSnapshot>(queryKeys.riskLimits())?.state.revision)
        : resumeOrders(action.revision, action.controlRevision, action.beforeSend),
    networkMode: 'always',
    retry: false,
    gcTime: 0,
    onSettled: () => recheck(client),
  });
}

export function useReconcileOrders() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ name, revision, beforeSend }: FromReview & { name: string; revision: string }) =>
      reconcileOrders(name, revision, beforeSend),
    networkMode: 'always',
    retry: false,
    gcTime: 0,
    onSettled: () => invalidateRuntime(client),
  });
}
