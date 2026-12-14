'use client';
import { useId, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { bindAccess } from '@/lib/api/http';
import { TransferCheckError } from '@/lib/api/errors';
import { transferStatus, fetchTransferImpact } from '@/lib/api/transfers';
import { sameInstruction } from '@/lib/transfer-evidence';
import type { TransferImpact } from '@/lib/types';
import { queryKeys } from './query-keys';

type Snapshot = TransferImpact | 'disabled' | 'access';

async function read(names: string[], authorized: boolean, signal?: AbortSignal): Promise<Snapshot> {
  const current = bindAccess();
  const status = await transferStatus(signal).catch(() => {
    throw new TransferCheckError('availability');
  });
  current();
  if (!status.history) return 'disabled';
  if (!authorized) return 'access';
  const data = await fetchTransferImpact(names, signal).catch(() => {
    throw new TransferCheckError('journal');
  });
  current();
  return data;
}

// Settlement removes a dependency. A new request, even with the same amount
// and count, cannot inherit an approval. A reconnect is not a new review.
function verify(previous: Snapshot, fresh: Snapshot) {
  if (typeof previous === 'string' || typeof fresh === 'string') {
    if (previous !== fresh) throw new TransferCheckError('availability');
    return;
  }
  const byID = new Map(previous.transfers.map((r) => [r.id, r]));
  for (const row of fresh.transfers) {
    const prior = byID.get(row.id);
    if (
      !prior ||
      prior.reviewKey !== row.reviewKey ||
      prior.account !== row.account ||
      prior.venue !== row.venue ||
      !sameInstruction(row, prior)
    )
      throw new TransferCheckError('changed');
  }
}

export function useTransferImpact(
  names: string[],
  access: { hasToken: boolean; revision: number },
) {
  const dialog = useId();
  const [generation, reset] = useState(0);
  const scope = [...new Set(names)].sort();
  const active = scope.length > 0;
  const query = useQuery({
    queryKey: queryKeys.transferImpact(scope, dialog, generation, access.revision),
    enabled: active,
    gcTime: 0,
    staleTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    queryFn: async ({ client, signal, queryKey }) => {
      const previous = client.getQueryData<Snapshot>(queryKey);
      const next = await read(scope, access.hasToken, signal);
      if (previous) verify(previous, next);
      return next;
    },
  });
  const shown = query.data;
  return {
    active,
    waiting: active && query.fetchStatus === 'fetching',
    error: query.fetchStatus === 'paused' ? new TransferCheckError('availability') : query.error,
    disabled: shown === 'disabled',
    needsAccess: shown === 'access',
    rows:
      typeof shown === 'object' && !query.error && query.fetchStatus !== 'paused'
        ? shown.transfers
        : [],
    refresh: () => reset((n) => n + 1),
    recheck: () => {
      if (active) void query.refetch();
    },
    async verify() {
      if (!active) return;
      if (!shown || shown === 'access' || query.error || query.fetchStatus !== 'idle')
        throw new TransferCheckError('journal');
      // Bypass the cache. Use only keys seen in the dialog, even if a new
      // request arrives between this read and the gateway's write barrier.
      verify(shown, await read(scope, access.hasToken));
      if (shown !== 'disabled') return shown.transfers.map((r) => r.reviewKey).join(',') || 'none';
    },
  };
}
