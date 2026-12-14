'use client';
import { skipToken, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import { API_BASE_URL } from '@/lib/api/http';
import { MissingOperationReceipt, UnsentOperation } from '@/lib/api/errors';
import type { FromReview } from '@/lib/api/control';
import { paperAction, type PaperAction } from '@/lib/api/simulations';
import { queryKeys } from './query-keys';

type Receipt =
  { phase: 'sending' } | { phase: 'unknown' } | { phase: 'queued'; orderId: string } | null;
const marker = (id: string) => 'meltica:paper-order:' + API_BASE_URL + ':' + id;

// Keep only the session reference during a document reload. A previous
// in-flight action needs the same manual check as a lost response.
function read(id: string): Receipt {
  try {
    if (window.sessionStorage.getItem(marker(id)) === 'sent') return { phase: 'unknown' };
  } catch {
    // The current document still has the in-memory receipt.
  }
  return null;
}

function record(client: QueryClient, id: string, receipt: Receipt) {
  client.setQueryData<Receipt>(queryKeys.paperOrder(id), receipt);
  try {
    if (receipt?.phase === 'sending' || receipt?.phase === 'unknown')
      window.sessionStorage.setItem(marker(id), 'sent');
    else window.sessionStorage.removeItem(marker(id));
  } catch {
    // No order body, credentials or retry instruction is persisted.
  }
}

export function usePaperOrderReceipt(id: string) {
  const client = useQueryClient();
  const queryKey = queryKeys.paperOrder(id);
  const { data } = useQuery<Receipt>({
    queryKey,
    queryFn: skipToken,
    initialData: () => read(id),
    gcTime: Infinity,
  });
  return {
    receipt: data,
    clear() {
      if (data && data.phase !== 'sending' && client.getQueryData(queryKey) === data)
        record(client, id, null);
    },
  };
}

// A lost browser acknowledgement is not proof that the sandbox rejected
// the instruction. A cancellation targets a known ID and is independent.
export async function dispatchPaper(client: QueryClient, input: PaperAction & FromReview) {
  if ('cancel' in input) return paperAction(input, input.beforeSend);
  const { id } = input;
  let sent = false;
  try {
    const accepted = await paperAction(input, () => {
      input.beforeSend();
      const current = client.getQueryData<Receipt>(queryKeys.paperOrder(id));
      const previous = current === undefined ? read(id) : current;
      if (previous && previous.phase !== 'queued')
        throw new UnsentOperation('Check the existing simulated order first.');
      sent = true;
      record(client, id, { phase: 'sending' });
    });
    record(client, id, { phase: 'queued', orderId: accepted.id });
    return accepted;
  } catch (error) {
    if (sent)
      record(client, id, error instanceof MissingOperationReceipt ? { phase: 'unknown' } : null);
    throw error;
  }
}
