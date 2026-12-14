'use client';
import { useId } from 'react';
import { useQuery } from '@tanstack/react-query';
import { readReview } from '@/lib/api/control';
import { queryKeys } from './query-keys';

// One approval per dialog, independent of the live query cache. Background
// refreshes must never silently replace the revision the operator reviewed.
export function useControlReview<T>(read: () => Promise<T>, enabled = true) {
  const dialog = useId();
  return useQuery({
    queryKey: queryKeys.approval(dialog),
    queryFn: () => readReview(read),
    enabled,
    gcTime: 0,
    staleTime: 'static',
    retry: false,
    networkMode: 'always',
    refetchOnMount: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
}
