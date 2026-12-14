'use client';

import type { FromReview } from '@/lib/api/control';
import { trackTask } from './use-task-receipts';
import { MissingOperationReceipt } from '@/lib/api/errors';
import { useQuery, useQueryClient, useMutation } from '@tanstack/react-query';
import type {
  MarketCursor,
  MarketInstrument,
  MarketScope,
  MarketSlice,
  MarketWindow,
} from '@/lib/types';
import {
  discoverMarkets,
  fetchFamilies,
  fetchInventory,
  fetchJobs,
  fetchMarket,
  fetchMarketEvents,
  fetchMarkets,
  fetchQuote,
  fetchReplay,
  startMarketTask,
  type Capture,
  stopJob,
  type MarketSearch,
} from '@/lib/api/markets';
import { queryKeys } from './query-keys';
import { useApiNotifications } from './use-api-notifications';

export function useMarketsQuery(search: MarketSearch) {
  return useQuery({
    queryKey: queryKeys.markets(search),
    queryFn: ({ signal }) => fetchMarkets(search, signal),
    // A later catalog page can already reflect retirements. Returning
    // must not resurrect listings from the previous page's cache.
    gcTime: 0,
  });
}
export function useMarketQuery(key: string) {
  return useQuery({
    queryKey: queryKeys.market(key),
    enabled: !!key,
    queryFn: ({ signal }) => fetchMarket(key, signal),
    gcTime: 0,
  });
}

// The catalog and single-instrument endpoint read the same full definition.
// A picker can return newer terms for an instrument that is already open.
export function useMarketSelection(onChoose: (item: MarketInstrument) => void) {
  const client = useQueryClient();
  return (item: MarketInstrument, readAt: number) => {
    const queryKey = queryKeys.market(item.key);
    const known = client.getQueryState<MarketInstrument>(queryKey);
    if (known && (!known.data || known.data.observedAt < item.observedAt)) {
      // Cancel an older read before it can restore a superseded listing.
      void client.cancelQueries({ queryKey, exact: true });
      client.setQueryData(queryKey, item, { updatedAt: readAt });
    }
    onChoose(item);
  };
}

export function useMarketFamiliesQuery(scope: MarketScope, enabled: boolean) {
  return useQuery({
    queryKey: queryKeys.families(scope),
    enabled,
    queryFn: ({ signal }) => fetchFamilies(scope, signal),
    staleTime: 60_000,
  });
}
export function useQuoteQuery(key: string, enabled: boolean) {
  return useQuery({
    queryKey: queryKeys.quote(key),
    enabled: !!key && enabled,
    queryFn: ({ signal }) => fetchQuote(key, signal),
    refetchInterval: 3500,
    retry: false,
  });
}
export function useMarketInventoryQuery(refresh = false) {
  return useQuery({
    queryKey: queryKeys.inventory(),
    queryFn: ({ signal }) => fetchInventory(signal),
    refetchInterval: refresh ? 5000 : false,
  });
}
export function useMarketEventsQuery(
  window?: MarketWindow,
  cursor?: MarketCursor,
  collecting = false,
) {
  return useQuery({
    queryKey: queryKeys.marketEvents(window, cursor),
    queryFn: ({ signal }) => fetchMarketEvents(window!, cursor, signal),
    enabled: !!window,
    gcTime: 60_000,
    // Paper sessions append to the same archive. While the selected
    // window still has holes, refresh their status as rows are repaired.
    refetchInterval: (q) => (collecting && q.state.data?.gaps.length ? 5000 : false),
  });
}
export function useMarketJobsQuery() {
  return useQuery({
    queryKey: queryKeys.jobs(),
    queryFn: ({ signal }) => fetchJobs(signal),
    refetchInterval: (query) => (query.state.data?.jobs.some((j) => !j.finished) ? 1500 : 10000),
  });
}
export function useDiscoverMutation() {
  const client = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();
  return useMutation({
    mutationFn: ({ scope, beforeSend }: FromReview & { scope: MarketScope }) =>
      discoverMarkets(scope, beforeSend),
    onSuccess: (data) =>
      notifySuccess({
        title: 'Catalog updated',
        description: ({ t }) => t('{count} instruments returned.', { count: data.count }),
      }),
    onError: (error) => notifyError({ title: 'Discovery failed', error }),
    onSettled: () => client.invalidateQueries({ queryKey: queryKeys.marketRoot() }),
  });
}

export function useCaptureMutation() {
  const client = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();
  return useMutation({
    mutationFn: ({ beforeSend, ...command }: Capture & FromReview) =>
      trackTask((remember) => startMarketTask(command, remember, beforeSend)),
    onSuccess: (job) =>
      notifySuccess({
        title: job.state === 'queued' ? 'Market task queued' : 'Task receipt recovered',
        description: job.window.key,
      }),
    onError: (error) => {
      if (!(error instanceof MissingOperationReceipt))
        notifyError({ title: 'Market task failed', error });
    },
    onSettled: () => client.invalidateQueries({ queryKey: queryKeys.jobs() }),
  });
}

export function useStopJobMutation() {
  const client = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();
  return useMutation({
    mutationFn: ({ id, beforeSend }: FromReview & { id: string }) => stopJob(id, beforeSend),
    onSuccess: () => notifySuccess({ title: 'Stop requested' }),
    onError: (error) =>
      notifyError({
        title:
          error instanceof MissingOperationReceipt ? 'Stop not confirmed' : 'Could not stop task',
        error,
      }),
    onSettled: (_, __, { id }) =>
      Promise.all([
        client.invalidateQueries({ queryKey: queryKeys.marketRoot() }),
        client.invalidateQueries({ queryKey: queryKeys.simulationIndex() }),
        client.invalidateQueries({ queryKey: queryKeys.simulation(id) }),
      ]),
  });
}

export function useReplayExportMutation() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: fetchReplay,
    gcTime: 0,
    onSuccess: ({ gaps }, range) => {
      // A late trade can uncover a sequence break even when an earlier
      // batch was complete. Never splice new gaps onto the old observations.
      const pages = { queryKey: queryKeys.archiveWindow(range) };
      const changed = client
        .getQueriesData<MarketSlice>(pages)
        .some(
          ([, page]) =>
            page &&
            (page.gaps.length !== gaps.length ||
              page.gaps.some((span, i) => span.from !== gaps[i].from || span.to !== gaps[i].to)),
        );
      if (changed) void client.resetQueries(pages);
    },
  });
}
