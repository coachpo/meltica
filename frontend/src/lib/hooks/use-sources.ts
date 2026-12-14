'use client';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import type { FromReview } from '@/lib/api/control';
import type { SourceOffer, SourceSnapshot, StrategySource, SourceSubscription } from '@/lib/types';
import {
  addSource,
  listSources,
  readSource,
  readSourceScript,
  registerSource,
  type ReviewedRegistration,
  removeSource,
  reviewSource,
  syncSource,
} from '@/lib/api/sources';
import { invalidateRuntime, queryKeys } from './query-keys';

const privateRead = { gcTime: 0, staleTime: 0, retry: false, refetchOnWindowFocus: false } as const;

export function useSources() {
  return useQuery({
    ...privateRead,
    queryKey: queryKeys.sourceList(),
    queryFn: ({ signal }) => listSources(signal),
  });
}
export function useSourceSnapshot(id: string) {
  return useQuery({
    ...privateRead,
    queryKey: queryKeys.sourceSnapshot(id),
    queryFn: ({ signal }) => readSource(id, signal),
  });
}
export function useSourceScript(id: string, commit: string, offer: SourceOffer) {
  return useQuery({
    ...privateRead,
    queryKey: queryKeys.sourceScript(id, commit, offer.hash),
    queryFn: ({ signal }) => readSourceScript(id, commit, offer, signal),
  });
}
function useReloadSources() {
  const client = useQueryClient();
  return () => client.invalidateQueries({ queryKey: queryKeys.sourceList() });
}
export function useAddSource() {
  return useMutation({
    mutationFn: ({ input, beforeSend }: FromReview & { input: SourceSubscription }) =>
      addSource(input, beforeSend),
    onSettled: useReloadSources(),
  });
}
export function useSyncSource() {
  return useMutation({
    mutationFn: ({ source, beforeSend }: FromReview & { source: StrategySource }) =>
      syncSource(source, beforeSend),
    onSettled: useReloadSources(),
  });
}
export function useRemoveSource() {
  const reload = useReloadSources();
  return useMutation({
    mutationFn: ({
      source,
      revision,
      beforeSend,
    }: FromReview & { source: StrategySource; revision: string }) =>
      removeSource(source, revision, beforeSend),
    onSettled: reload,
  });
}
export function useReviewRegistration() {
  const reload = useReloadSources();
  return useMutation({
    mutationFn: ({
      snapshot,
      selection,
      moveLatest,
      beforeSend,
    }: FromReview & {
      snapshot: SourceSnapshot;
      selection: SourceOffer[];
      moveLatest: string[];
    }) => reviewSource(snapshot, selection, moveLatest, beforeSend),
    onError: reload,
  });
}
export function useRegisterSource() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ review, beforeSend }: FromReview & { review: ReviewedRegistration }) =>
      registerSource(review, beforeSend),
    onSettled: () => invalidateRuntime(client),
  });
}
