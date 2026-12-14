import type { ReactNode } from 'react';
import { act, renderHook, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { QueryClientProvider } from '@tanstack/react-query';
import { http, HttpResponse } from 'msw';
import { barrier } from '../../../scripts/testing/barrier';
import { server } from '@/mocks/server';
import { contract } from '@/mocks/markets';
import { createQueryClient } from '@/lib/react-query';
import { useMarketQuery, useMarketSelection } from './use-markets';

it('keeps new catalog terms when an older detail arrives or an older picker row is selected', async () => {
  const client = createQueryClient();
  const proceed = barrier(),
    reading = barrier(),
    done = barrier();
  const chosen = vi.fn();
  server.use(
    http.get('http://127.0.0.1:8880/markets/instrument', async () => {
      reading.release();
      await proceed.ready;
      done.release();
      return HttpResponse.json(contract);
    }),
  );
  const view = renderHook(
    () => ({ detail: useMarketQuery(contract.key), select: useMarketSelection(chosen) }),
    {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    },
  );
  const delisted = { ...contract, observedAt: contract.observedAt + 1, listed: false };
  const readAt = Date.now() - 1;
  try {
    await reading.ready;
    await act(async () => view.result.current.select(delisted, readAt));
    await waitFor(() => expect(view.result.current.detail.data).toEqual(delisted));
    expect(view.result.current.detail.isFetching).toBe(false);
    await act(async () => {
      proceed.release();
      await done.ready;
      view.result.current.select(contract, readAt + 1);
    });
    expect(view.result.current.detail.data).toEqual(delisted);
    expect(view.result.current.detail.dataUpdatedAt).toBe(readAt);
    expect(chosen).toHaveBeenCalledTimes(2);
  } finally {
    proceed.release();
    view.unmount();
    client.clear();
  }
});
