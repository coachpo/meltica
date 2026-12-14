'use client';
import { onContextUnverified } from '@/lib/api/http';
import { fetchContextStatus, type ReviewedWrite } from '@/lib/api/control';
import { useEffect, useRef } from 'react';
import {
  isUnverifiedContext,
  transferReviewProblem,
  MissingRestoreReceipt,
} from '@/lib/api/errors';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { fetchContextBackup, restoreContextBackup } from '@/lib/api/context';
import type { ContextStatus, ContextBackupPayload, RestoreContextResponse } from '@/lib/types';
import { invalidateRuntime, queryKeys } from './query-keys';
import { useApiNotifications } from './use-api-notifications';

export function useContextStatusQuery() {
  const client = useQueryClient();
  const previous = useRef<ContextStatus['contextState'] | undefined>(undefined);
  useEffect(
    () =>
      onContextUnverified((state) => {
        const queryKey = queryKeys.contextStatus();
        void client.cancelQueries({ queryKey, exact: true });
        client.setQueryData<ContextStatus>(queryKey, state);
      }),
    [client],
  );
  const status = useQuery({
    queryKey: queryKeys.contextStatus(),
    queryFn: ({ signal }) => fetchContextStatus(signal),
    refetchInterval: 15_000,
    retry: false,
  });
  useEffect(() => {
    const value = status.data?.contextState;
    if (value === undefined || previous.current === value) return;
    const changed = previous.current !== undefined;
    previous.current = value;
    if (changed) {
      void invalidateRuntime(client);
      void client.invalidateQueries({ queryKey: queryKeys.transferStatus() });
    }
  }, [client, status.data]);
  return status;
}

export function useContextBackupQuery(enabled = true) {
  return useQuery<ContextBackupPayload>({
    queryKey: queryKeys.contextBackup(),
    queryFn: ({ signal }) => fetchContextBackup(signal),
    enabled,
    staleTime: 60_000,
  });
}

export function useRestoreContextBackupMutation() {
  const queryClient = useQueryClient();
  const { notifyError } = useApiNotifications();

  return useMutation<
    RestoreContextResponse,
    unknown,
    ReviewedWrite<ContextBackupPayload> & { transferReview?: string }
  >({
    mutationFn: ({ input, revision, transferReview, beforeSend }) =>
      restoreContextBackup(input, revision, transferReview, beforeSend),
    onSettled: () => invalidateRuntime(queryClient),
    onError: (error) => {
      if (error instanceof MissingRestoreReceipt) return;
      if (isUnverifiedContext(error) || transferReviewProblem(error)) return;
      notifyError({
        title: 'Restore failed',
        error,
        fallbackMessage: 'Unable to restore context backup.',
      });
    },
  });
}
