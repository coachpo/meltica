'use client';
import type { TransferRecord, TransferConfirmation } from '@/lib/types';
import type { FromReview } from '@/lib/api/control';
import { mergeTransfer, type TransferAttempt } from '@/lib/transfer-evidence';
import { ApiError, UnsentOperation } from '@/lib/api/errors';
import {
  skipToken,
  useQuery,
  useMutation,
  useQueryClient,
  type QueryClient,
} from '@tanstack/react-query';
import {
  type TransferFilter,
  reviewedTerms,
  transferStatus,
  listTransfers,
  getTransfer,
  inspectAccount,
  reviewTransfer,
  submitTransfer,
  checkTransfer,
} from '@/lib/api/transfers';
import { queryKeys, restartQueries } from './query-keys';
import { useApiNotifications } from './use-api-notifications';

export function useTransferStatus(enabled = true) {
  return useQuery({
    queryKey: queryKeys.transferStatus(),
    enabled,
    queryFn: ({ signal }) => transferStatus(signal),
  });
}
export function useTransferIndex(filter: TransferFilter, enabled = true) {
  const client = useQueryClient();
  return useQuery({
    queryKey: queryKeys.transferIndex(filter),
    enabled,
    queryFn: async ({ signal }) => {
      const opened = session(client);
      const page = await listTransfers(filter, signal);
      if (!signal.aborted && opened && opened === session(client)) remember(client, page.transfers);
      return page;
    },
    retry: false,
    gcTime: 0,
    staleTime: 0,
    refetchOnWindowFocus: false,
  });
}
export function useTransferRecord(value: TransferAttempt) {
  const client = useQueryClient();
  return useQuery({
    queryKey: queryKeys.transfer(value.id),
    queryFn: async ({ signal }) => {
      const opened = session(client);
      const baseline = client.getQueryData<Inbox>(inboxKey)?.entries[value.id];
      const record = await getTransfer(value.id, signal);
      if (!signal.aborted && opened && opened === session(client)) {
        const previous = baseline ?? value;
        remember(client, [record], previous, true);
        // A successful local lookup can change membership in a filtered
        // page, or correct a conflicting list. Do not start a venue lookup.
        const current = client.getQueryData<Inbox>(inboxKey)?.entries[value.id];
        if (
          current &&
          !current.conflict &&
          (previous.conflict || previous.result?.state !== current.result?.state)
        ) {
          void restartQueries(client, queryKeys.transferIndexes());
        }
      }
      return record;
    },
    retry: false,
    gcTime: 0,
    staleTime: 0,
    refetchOnWindowFocus: false,
  });
}

// Signed venue reads are also manual. Switching tabs, reconnecting or
// invalidating history must not initiate an exchange request.
export function useInspectAccount() {
  return useMutation({ mutationFn: inspectAccount, gcTime: 0 });
}
export function useReviewTransfer() {
  return useMutation({ mutationFn: reviewTransfer, gcTime: 0 });
}
function useRefreshTransferViews() {
  const client = useQueryClient();
  return () =>
    Promise.all([
      restartQueries(client, queryKeys.transfers()),
      restartQueries(client, queryKeys.providers()),
      restartQueries(client, queryKeys.instances()),
    ]);
}
interface Inbox {
  latest?: string;
  entries: Record<string, TransferAttempt>;
}

const inboxKey = queryKeys.transferInbox();
const differentTerms = 'transfer request ID already bound to different terms';
function session(client: QueryClient) {
  return client.getQueryCache().find({ queryKey: inboxKey, exact: true });
}

// Never re-create a revoked inbox from a request that was already in flight.
// Only keep attempts explicitly submitted, opened or checked in this tab.
function remember(
  client: QueryClient,
  records: TransferRecord[],
  opened?: TransferAttempt,
  detail = false,
) {
  client.setQueryData<Inbox>(inboxKey, (previous) => {
    let changed: Record<string, TransferAttempt> | undefined;
    for (const record of records) {
      const known = previous?.entries[record.id];
      const attempt = known ?? opened;
      if (!attempt) continue;
      // A contradiction in any view blocks signed checks everywhere. Only
      // a matching single-record read begun after the warning can clear it.
      // An explicit ID collision on submit is not recoverable by lookup.
      const rechecking =
        detail &&
        attempt.conflict &&
        opened === known &&
        known?.reason !== differentTerms &&
        (!known?.result || BigInt(record.journalVersion) >= BigInt(known.result.journalVersion));
      const next = mergeTransfer(rechecking ? { ...attempt, conflict: false } : attempt, record);
      if (next === known) continue;
      changed ??= { ...previous?.entries };
      changed[record.id] = next;
    }
    return changed ? { latest: previous?.latest, entries: changed } : previous;
  });
}

// Only tab memory. AccessProvider removes this entire query family on
// replacement or revocation; no confirmation proof is retained here.
export function useTransferInbox() {
  const { data } = useQuery<Inbox>({ queryKey: inboxKey, queryFn: skipToken, gcTime: Infinity });
  return (
    data && { entries: data.entries, last: data.latest ? data.entries[data.latest] : undefined }
  );
}

export function useSubmitTransfer() {
  const client = useQueryClient();
  const { notifyError } = useApiNotifications();
  const refresh = useRefreshTransferViews();
  return useMutation({
    mutationFn: ({ beforeSend, ...body }: TransferConfirmation & FromReview) =>
      submitTransfer(body, () => {
        beforeSend();
        // Remember only requests admitted to transport. A review closed
        // during preparation must never masquerade as an unknown debit.
        const terms = reviewedTerms(body.review);
        const id = terms.id;
        client.setQueryData<Inbox>(inboxKey, (prev) => ({
          latest: id,
          entries: { ...prev?.entries, [id]: { id, terms, pending: true } },
        }));
      }),
    onMutate: () => session(client),
    retry: false,
    networkMode: 'always',
    gcTime: 0,
    onSettled: (result, error, { review: { id } }, opened) => {
      if (error instanceof UnsentOperation || !opened || opened !== session(client)) return;
      if (error && client.getQueryData<Inbox>(inboxKey)?.latest === id) {
        notifyError({
          title: 'Check the transfer journal before taking another action',
          description: 'Do not resubmit. Verify the original request ID.',
        });
      }
      const reason =
        error instanceof ApiError && error.status && error.status >= 400 && error.status < 500
          ? error.payload?.error
          : undefined;
      client.setQueryData<Inbox>(inboxKey, (prev) => {
        if (!prev) return;
        const attempt = mergeTransfer(prev.entries[id], result);
        const conflict = attempt.conflict || reason === differentTerms;
        const entry = { ...attempt, conflict, pending: false, failure: !!error, reason };
        return { ...prev, entries: { ...prev.entries, [id]: entry } };
      });
      return refresh();
    },
  });
}
export function useCheckTransfer() {
  const client = useQueryClient();
  const refresh = useRefreshTransferViews();
  return useMutation({
    mutationFn: ({ prior, beforeSend }: FromReview & { prior: TransferRecord }) =>
      checkTransfer(prior, () => {
        beforeSend();
        const known = client.getQueryData<Inbox>(inboxKey)?.entries[prior.id];
        if (known && mergeTransfer(known, prior).conflict)
          throw new UnsentOperation('Conflicting transfer details');
      }),
    gcTime: 0,
    onMutate: () => session(client),
    onSettled: (result, error, { prior }, opened) => {
      if (error instanceof UnsentOperation || !opened || opened !== session(client)) return;
      if (result) remember(client, [result], { id: prior.id, result: prior });
      return refresh();
    },
  });
}
