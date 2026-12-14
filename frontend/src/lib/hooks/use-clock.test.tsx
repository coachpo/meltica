import type { ReactNode } from 'react';
import { act, renderHook, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { QueryClientProvider, useQuery } from '@tanstack/react-query';
import { barrier } from '../../../scripts/testing/barrier';
import { createQueryClient } from '@/lib/react-query';
import { queryKeys } from './query-keys';
import { useSnapshotStale } from './use-clock';

it('distinguishes write invalidation from cache age and follows the exact filtered query', async () => {
  const client = createQueryClient();
  const page = (offset: number) =>
    queryKeys.strategyModuleUsage('probe', { limit: 25, offset, includeStopped: true });
  const response = barrier();
  const load = vi.fn(async () => {
    await response.ready;
    return { count: 0 };
  });
  for (const offset of [0, 25]) client.setQueryData(page(offset), { count: 0 });
  const screen = renderHook(
    (offset: number) => {
      const queryKey = page(offset);
      const query = useQuery({ queryKey, queryFn: load, staleTime: 0, refetchOnMount: false });
      return {
        expired: useSnapshotStale(query, 60000, queryKey),
        canRefetch: query.isStale,
        reading: query.isFetching,
      };
    },
    {
      initialProps: 0,
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={client}>{children}</QueryClientProvider>
      ),
    },
  );
  expect(screen.result.current.canRefetch).toBe(true);
  expect(screen.result.current.expired).toBe(false);
  await act(async () => {
    await client.invalidateQueries({ queryKey: page(25), refetchType: 'none' });
  });
  expect(load).not.toHaveBeenCalled();
  expect(screen.result.current.expired).toBe(false);
  screen.rerender(25);
  expect(screen.result.current.expired).toBe(true);
  expect(screen.result.current.reading).toBe(true);
  expect(load).toHaveBeenCalledOnce();
  await act(async () => {
    response.release();
  });
  await waitFor(() => expect(screen.result.current.expired).toBe(false));
  expect(load).toHaveBeenCalledOnce();
  await act(async () => {
    await client.invalidateQueries({ queryKey: queryKeys.strategies(), refetchType: 'none' });
  });
  expect(screen.result.current.expired).toBe(true);
  expect(load).toHaveBeenCalledOnce();
  screen.unmount();
  client.clear();
});
