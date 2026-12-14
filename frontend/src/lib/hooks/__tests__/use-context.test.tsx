import { expect, it } from 'vitest';
import { act, renderHook, waitFor } from '@testing-library/react';
import { QueryClientProvider } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { createQueryClient } from '@/lib/react-query';
import { fetchRiskLimits } from '@/lib/api/risk';
import { fetchContextBackup } from '@/lib/api/context';
import { invalidateRuntime } from '../query-keys';
import { useContextBackupQuery, useContextStatusQuery } from '../use-context';

const backup = 'http://127.0.0.1:8880/context/backup';

function setup() {
  const client = createQueryClient();
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  return { client, wrapper };
}

it('reads the new snapshot after a write even when the first response has not arrived', async () => {
  const risk = (await fetchRiskLimits()).limits;
  const { client, wrapper } = setup();
  let release!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  let reads = 0;
  server.use(
    http.get(backup, async () => {
      const first = ++reads === 1;
      if (first) await wait;
      return HttpResponse.json({
        providers: [],
        lambdas: [],
        risk: { ...risk, orderBurst: first ? 10 : 17 },
      });
    }),
  );
  const { result, unmount } = renderHook(() => useContextBackupQuery(), { wrapper });
  try {
    await waitFor(() => expect(reads).toBe(1));
    await act(async () => {
      const written = invalidateRuntime(client);
      release();
      await written;
    });
    await waitFor(() => expect(result.current.data?.risk.orderBurst).toBe(17));
    expect(reads).toBe(2);
  } finally {
    release();
    unmount();
    client.clear();
  }
});

it('a direct unverified export takes priority over an older status poll until a new reading', async () => {
  const { client, wrapper } = setup();
  let release!: () => void;
  const wait = new Promise<void>((resolve) => {
    release = resolve;
  });
  let reads = 0;
  server.use(
    http.get('http://127.0.0.1:8880/control/revision', async () => {
      if (++reads === 2) await wait;
      return HttpResponse.json({ contextState: 'ready', revision: 'confirmed' });
    }),
    http.get(backup, () =>
      HttpResponse.json({ status: 'error', error: 'context_restore_unverified' }, { status: 503 }),
    ),
  );
  const { result, unmount } = renderHook(() => useContextStatusQuery(), { wrapper });
  try {
    await waitFor(() => expect(result.current.data).toEqual({ contextState: 'ready' }));
    const pending = result.current.refetch();
    await waitFor(() => expect(reads).toBe(2));
    await act(async () => {
      await expect(fetchContextBackup()).rejects.toMatchObject({ status: 503 });
      release();
      await pending;
    });
    await waitFor(() =>
      expect(result.current.data).toEqual({ contextState: 'restore_unverified' }),
    );
    expect(reads).toBe(2);
    await act(async () => {
      await result.current.refetch();
    });
    await waitFor(() => expect(result.current.data).toEqual({ contextState: 'ready' }));
    expect(reads).toBe(3);
  } finally {
    release();
    unmount();
    client.clear();
  }
});
