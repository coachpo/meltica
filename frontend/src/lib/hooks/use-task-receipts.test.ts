import { it, expect, vi } from 'vitest';
import { renderHook, act } from '@testing-library/react';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { localReport } from '@/mocks/simulations';
import { launchSimulation } from '@/lib/api/simulations';
import { startMarketTask, fetchJobs } from '@/lib/api/markets';
import { MissingTaskReceipt, UnsentOperation } from '@/lib/api/errors';
import {
  acknowledgeTask,
  dismissTask,
  foundTask,
  trackTask,
  useLaunchBlocked,
  useTaskReceipts,
} from './use-task-receipts';

const series = localReport.request.window;
const base = 'http://127.0.0.1:8880';

it('stores only the public lookup tuple while the launch is in flight, then removes it on handoff or rejection', async () => {
  const job = (await fetchJobs()).jobs[0];
  let observed: unknown;
  let reject = false;
  let count = 0;
  const dispatch = () =>
    trackTask((remember) =>
      launchSimulation(
        {
          mode: 'backtest',
          payload: {
            ...localReport.request,
            config: { note: 'operator draft' },
            observedAt: localReport.instrument.observedAt,
          },
        },
        remember,
      ),
    );
  server.use(
    http.post(base + '/simulations/backtest', async ({ request }) => {
      count++;
      const launchId = request.headers.get('X-Meltica-Launch-ID');
      observed = JSON.parse(window.sessionStorage.getItem(window.sessionStorage.key(0)!)!);
      expect(observed).toEqual([{ kind: 'backtest', launchId, window: series }]);
      await expect(dispatch()).rejects.toThrow('Check the existing task');
      if (reject) return HttpResponse.json({ error: 'invalid configuration' }, { status: 422 });
      return HttpResponse.json(
        { ...job, window: series, kind: 'backtest', launchId },
        { status: 202 },
      );
    }),
  );
  const receipt = await dispatch();
  expect(receipt).toMatchObject({ kind: 'backtest', id: job.id });
  // The dialog can still be waiting for updated queries or a second feed.
  expect(JSON.parse(window.sessionStorage.getItem(window.sessionStorage.key(0)!)!)).toEqual(
    observed,
  );
  acknowledgeTask(receipt);
  expect(window.sessionStorage.length).toBe(0);
  reject = true;
  await expect(dispatch()).rejects.toMatchObject({ status: 422 });
  expect(count).toBe(2);
  expect(window.sessionStorage.length).toBe(0);
});

it('blocks a batch with a missing reference receipt without blocking another feed, even when session storage is denied', async () => {
  const reference = { ...series, feed: 'mark1m' };
  const hook = renderHook(() => ({
    pending: useTaskReceipts(),
    tradesOnly: useLaunchBlocked('history', series),
    allFeeds: useLaunchBlocked('history', series, reference),
    recording: useLaunchBlocked('record', reference),
  }));
  const write = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
    throw new Error('unavailable');
  });
  try {
    let posts = 0;
    server.use(
      http.post(base + '/markets/history', () => {
        posts++;
        return HttpResponse.error();
      }),
    );
    const send = () =>
      trackTask((remember) => startMarketTask({ kind: 'history', payload: reference }, remember));
    await act(async () => {
      await expect(send()).rejects.toBeInstanceOf(MissingTaskReceipt);
    });
    expect(hook.result.current).toMatchObject({
      allFeeds: true,
      tradesOnly: false,
      recording: false,
    });
    expect(hook.result.current.pending).toHaveLength(1);
    const id = hook.result.current.pending[0].launch.launchId;
    await expect(send()).rejects.toThrow('Check the existing task');
    expect(posts).toBe(1);
    act(() => foundTask(id, '10203040-1020-4000-8000-102030405066'));
    expect(hook.result.current.allFeeds).toBe(false);
    act(() => dismissTask(id));
    expect(hook.result.current.pending).toHaveLength(0);
  } finally {
    hook.unmount();
    write.mockRestore();
  }
});

it('does not save or look up a launch when the review expires in header preparation', async () => {
  let left = false;
  const calls = vi.fn();
  const storage = vi.spyOn(Storage.prototype, 'setItem');
  server.use(
    http.post(base + '/markets/history', () => {
      calls();
      return HttpResponse.error();
    }),
    http.get(base + '/markets/jobs', () => {
      calls();
      return HttpResponse.json({ jobs: [] });
    }),
  );
  try {
    const attempt = trackTask((remember) =>
      startMarketTask({ kind: 'history', payload: series }, remember, () => {
        if (left) throw new UnsentOperation('Review closed');
      }),
    );
    left = true;
    await expect(attempt).rejects.toBeInstanceOf(UnsentOperation);
    expect(calls).not.toHaveBeenCalled();
    expect(storage).not.toHaveBeenCalled();
    expect(window.sessionStorage.length).toBe(0);
  } finally {
    storage.mockRestore();
  }
});
