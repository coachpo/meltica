import { describe, expect, it, vi, afterEach } from 'vitest';
import { z } from 'zod';
import { act, renderHook } from '@testing-library/react';
import { confirmedOperation, UnsentOperation } from '@/lib/api/errors';
import { createHttpClient, setControlToken } from '@/lib/api/http';
import { useReviewScope } from './use-review-scope';
import { barrier } from '../../../scripts/testing/barrier';

afterEach(() => setControlToken(''));

describe('review ownership at dispatch', () => {
  for (const cause of ['unmount', 'history', 'pagehide', 'access'] as const) {
    it('does not send an operation held in header preparation after ' + cause, async () => {
      const request = vi.fn().mockResolvedValue(new Response('{}'));
      const { result, unmount } = renderHook(() => useReviewScope());
      const { beforeSend } = result.current.capture();
      const headers = barrier(),
        started = barrier();
      const client = createHttpClient({
        fetchImplementation: request,
        telemetryHeaders: async () => {
          started.release();
          await headers.ready;
          return {};
        },
      });
      const pending = confirmedOperation('missing', () =>
        client.request({ path: '/providers/old', method: 'DELETE', beforeSend }),
      );
      await started.ready;
      if (cause === 'unmount') unmount();
      else
        act(() => {
          if (cause === 'history') {
            window.history.pushState(null, '', '?other');
            window.dispatchEvent(new PopStateEvent('popstate'));
            window.history.replaceState(null, '', location.pathname);
            window.dispatchEvent(new PopStateEvent('popstate'));
          } else if (cause === 'pagehide') window.dispatchEvent(new Event('pagehide'));
          else {
            setControlToken('new-tab');
            setControlToken('');
          }
        });
      headers.release();
      await expect(pending).rejects.toBeInstanceOf(UnsentOperation);
      expect(request).not.toHaveBeenCalled();
      if (cause !== 'unmount') unmount();
    });
  }
  it('does not abort or replay an operation that already reached transport', async () => {
    const response = barrier(),
      sent = barrier();
    let signal: AbortSignal | undefined;
    const request = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      signal = init?.signal ?? undefined;
      sent.release();
      await response.ready;
      return new Response('{"status":"removed"}');
    });
    const { result, unmount } = renderHook(() => useReviewScope());
    const { beforeSend } = result.current.capture();
    const client = createHttpClient({ fetchImplementation: request });
    const pending = confirmedOperation('missing', () =>
      client.requestJson({
        path: '/providers/old',
        method: 'DELETE',
        beforeSend,
        schema: z.strictObject({ status: z.literal('removed') }),
      }),
    );
    await sent.ready;
    unmount();
    response.release();
    expect(signal?.aborted).toBe(false);
    await expect(pending).resolves.toEqual({ status: 'removed' });
    expect(request).toHaveBeenCalledTimes(1);
  });
});
