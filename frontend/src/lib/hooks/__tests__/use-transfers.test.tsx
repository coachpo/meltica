import { afterEach, expect, it } from 'vitest';
import { act, renderHook, waitFor, screen } from '@testing-library/react';
import { QueryClientProvider, onlineManager } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { ToastProvider } from '@/components/ui/toast-provider';
import { createQueryClient } from '@/lib/react-query';
import { useReviewScope } from '../use-review-scope';
import { queryKeys } from '../query-keys';
import { UnsentOperation } from '@/lib/api/errors';
import { setControlToken } from '@/lib/api/http';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { pendingTransfer, transferInput } from '@/mocks/transfers';
import {
  useTransferIndex,
  useTransferInbox,
  useReviewTransfer,
  useInspectAccount,
  useSubmitTransfer,
  useCheckTransfer,
} from '../use-transfers';

afterEach(() => {
  onlineManager.setOnline(true);
  setControlToken('');
});
it('refresh and reconnect never repeat a submission or initiate a signed account read', async () => {
  const client = createQueryClient();
  const calls: string[] = [];
  const observe = ({ request }: { request: Request }) => {
    if (request.method === 'POST') calls.push(new URL(request.url).pathname);
  };
  server.events.on('request:start', observe);
  server.use(http.post('http://127.0.0.1:8880/transfers', () => HttpResponse.error()));
  setControlToken('test-tab');
  const { result, unmount } = renderHook(
    () => ({
      scope: useReviewScope(),
      list: useTransferIndex({}),
      inbox: useTransferInbox(),
      inspect: useInspectAccount(),
      preview: useReviewTransfer(),
      send: useSubmitTransfer(),
      check: useCheckTransfer(),
    }),
    {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>
          <ToastProvider>{children}</ToastProvider>
        </QueryClientProvider>
      ),
    },
  );
  try {
    await waitFor(() => expect(result.current.list.data?.transfers[0]).toEqual(pendingTransfer));
    expect(calls).toEqual([]);
    await act(async () => {
      await result.current.inspect.mutateAsync('fixture');
      const review = await result.current.preview.mutateAsync(transferInput);
      const closed = result.current.scope.capture();
      window.dispatchEvent(new Event('pagehide'));
      await expect(
        result.current.send.mutateAsync({ review, confirm: true, beforeSend: closed.beforeSend }),
      ).rejects.toBeInstanceOf(UnsentOperation);
      expect(client.getQueryData(queryKeys.transferInbox())).toBeUndefined();
      await expect(
        result.current.send.mutateAsync({
          review,
          confirm: true,
          beforeSend: result.current.scope.capture().beforeSend,
        }),
      ).rejects.toThrow();
      onlineManager.setOnline(false);
      onlineManager.setOnline(true);
      await client.refetchQueries();
    });
    await waitFor(() =>
      expect(result.current.inbox?.last).toMatchObject({ id: pendingTransfer.id, failure: true }),
    );
    expect(JSON.stringify(result.current.inbox)).not.toContain('proof');
    const receipt = screen.getByRole('region', { name: 'Notifications' });
    expect(receipt).toHaveTextContent('Do not resubmit. Verify the original request ID.');
    expect(receipt).not.toHaveTextContent(pendingTransfer.id);
    expect(calls).toEqual(['/transfers/inspect', '/transfers/review', '/transfers']);
    await act(async () => {
      await result.current.check.mutateAsync({
        prior: pendingTransfer,
        beforeSend: result.current.scope.capture().beforeSend,
      });
    });
    expect(calls).toEqual([
      '/transfers/inspect',
      '/transfers/review',
      '/transfers',
      '/transfers/' + pendingTransfer.id + '/check',
    ]);
  } finally {
    server.events.removeListener('request:start', observe);
    unmount();
    client.clear();
  }
});
