'use client';
import { useQuery } from '@tanstack/react-query';
import { fetchJournal, fetchJournalExecutions, type JournalFilters } from '@/lib/api/orders';
import { queryKeys } from './query-keys';

// Keep private history out of the inactive cache. A new token receives
// neither the preceding query's result nor a stale details panel.
const policy = { gcTime: 0, retry: false, staleTime: 0, refetchOnWindowFocus: false } as const;
export function useOrderJournal(filters: JournalFilters) {
  return useQuery({
    ...policy,
    queryKey: queryKeys.journalOrders(filters),
    queryFn: ({ signal }) => fetchJournal(filters, signal),
    refetchInterval: 10000,
  });
}

export function useFillJournal(orderId: string, offset: number, limit: number) {
  return useQuery({
    ...policy,
    queryKey: queryKeys.journalExecutions(orderId, offset, limit),
    queryFn: ({ signal }) => fetchJournalExecutions(orderId, offset, limit, signal),
    refetchInterval: 10000,
  });
}
