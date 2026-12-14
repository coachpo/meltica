import { describe, expect, it } from 'vitest';
import {
  useInstanceBalancesQuery,
  useInstanceExecutionsQuery,
  useInstanceOrdersQuery,
} from '@/lib/hooks/use-instances';
import { ReactNode } from 'react';
import { renderHook, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useProvidersQuery, useProviderView } from '@/lib/hooks/use-providers';

function createWrapper() {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
      },
    },
  });

  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
  };
}

describe('useProvidersQuery', () => {
  it('returns providers from the API', async () => {
    const wrapper = createWrapper();
    const { result } = renderHook(() => useProvidersQuery(), { wrapper });

    await waitFor(() => {
      expect(result.current.isSuccess).toBe(true);
    });

    expect(result.current.data?.rows.length).toBe(1);
    expect(result.current.data?.rows[0].name).toBe('binance-spot');
  });
});

describe('useProviderView', () => {
  it('matches a provider detail with its current inventory', async () => {
    const wrapper = createWrapper();
    const { result } = renderHook(() => useProviderView('binance-spot', useProvidersQuery()), {
      wrapper,
    });

    await waitFor(() => {
      expect(result.current.query.isSuccess).toBe(true);
    });

    expect(result.current.item?.identifier).toBe('binance');
    expect(result.current.verified).toBe(true);
  });
});

it('orders balance history across providers using millisecond snapshots', async () => {
  const { result } = renderHook(
    () => useInstanceBalancesQuery(['binance-spot', 'second', 'binance-spot'], 10, true),
    { wrapper: createWrapper() },
  );
  await waitFor(() => expect(result.current.isSuccess).toBe(true));
  expect(result.current.data?.balances.map((entry) => entry.provider)).toEqual([
    'second',
    'binance-spot',
  ]);
  expect(result.current.data?.count).toBe(2);
  expect(new Date(result.current.data!.balances[0].snapshotAt).toISOString()).toBe(
    '2026-01-01T10:00:00.700Z',
  );
});

it('matches executed orders to fills without losing sub-second timing', async () => {
  const { result } = renderHook(
    () => ({
      orders: useInstanceOrdersQuery('momentum-eur', {
        originId: 'bb6fbd04-4295-450e-a920-f69129260573',
        state: ['FILLED'],
      }),
      fills: useInstanceExecutionsQuery('momentum-eur', {
        originId: 'bb6fbd04-4295-450e-a920-f69129260573',
      }),
    }),
    { wrapper: createWrapper() },
  );
  await waitFor(() =>
    expect(result.current.orders.isSuccess && result.current.fills.isSuccess).toBe(true),
  );
  const order = result.current.orders.data!.orders[0];
  const fill = result.current.fills.data!.executions[0];
  expect(fill.orderId).toBe(order.id);
  expect(fill.tradedAt).toBe(order.completedAt);
  expect(fill.tradedAt - order.placedAt).toBe(250);
  expect(new Date(order.placedAt).getUTCFullYear()).toBe(2026);
});

it('drops previous history when the same display name moves to another definition', async () => {
  const { result, rerender } = renderHook(
    ({ originId }: { originId: string }) => ({
      orders: useInstanceOrdersQuery('momentum-eur', { originId }),
      fills: useInstanceExecutionsQuery('momentum-eur', { originId }),
    }),
    {
      initialProps: { originId: 'bb6fbd04-4295-450e-a920-f69129260573' },
      wrapper: createWrapper(),
    },
  );
  await waitFor(() =>
    expect(result.current.orders.isSuccess && result.current.fills.isSuccess).toBe(true),
  );
  rerender({ originId: '3bc0451c-a641-4c8f-a256-5918333bd37c' });
  expect(result.current.orders.data).toBeUndefined();
  expect(result.current.fills.data).toBeUndefined();
  await waitFor(() =>
    expect(result.current.orders.isError && result.current.fills.isError).toBe(true),
  );
});
