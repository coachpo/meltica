'use client';

import { useSyncExternalStore } from 'react';
import { z } from 'zod';
import { API_BASE_URL } from '@/lib/api/http';
import { MissingTaskReceipt, UnsentOperation, type TaskLaunch } from '@/lib/api/errors';
import { marketWindowSchema } from '@/lib/api/markets';
import type { MarketJob, MarketSeries } from '@/lib/types';
import { sameSeries, validUTC } from '@/lib/markets';

const launch = z.object({
  launchId: z.uuidv4(),
  kind: z.enum(['paper', 'backtest', 'history', 'record']),
  window: marketWindowSchema.refine(
    (w) => (w.from === 0 && w.to === 0) || (validUTC(w.from) && validUTC(w.to) && w.to > w.from),
  ),
});
type Receipt = { launch: TaskLaunch; taskId?: string };
const cacheKey = 'meltica:task-lookups:' + API_BASE_URL;
const listeners = new Set<() => void>();
const empty: Receipt[] = [];
// Includes a 202 while the caller refreshes related views. Only the
// original review can hand it off to the UI or the tab's receipt list.
const reviewing = new Map<string, TaskLaunch>();
let current: Receipt[] | undefined;

function read() {
  if (current) return current;
  try {
    const data = JSON.parse(window.sessionStorage.getItem(cacheKey) ?? '[]');
    current = z
      .array(launch)
      .parse(data)
      .map((launch) => ({ launch }));
  } catch {
    current = empty;
  }
  return current;
}

function persist() {
  // Save only the public lookup tuple. A reload during a POST must not
  // turn the original request into a second editable copy of its payload.
  const pending = [...reviewing.values(), ...read().map((r) => r.launch)];
  try {
    if (pending.length) window.sessionStorage.setItem(cacheKey, JSON.stringify(pending));
    else window.sessionStorage.removeItem(cacheKey);
  } catch {
    // When browser storage is disabled the running tab still has its copy.
  }
}

function update(next: Receipt[]) {
  current = next;
  persist();
  listeners.forEach((fn) => fn());
}

// Keep the response and command local to this tab, including when a
// component unmounts while waiting for the gateway. Never reissue a POST.
export async function trackTask(
  send: (remember: (command: TaskLaunch) => void) => Promise<MarketJob>,
) {
  let command: TaskLaunch | undefined;
  try {
    return await send((input) => {
      const conflict = (other: TaskLaunch) =>
        input.kind === other.kind && sameSeries(input.window, other.window);
      if (
        [...reviewing.values()].some(conflict) ||
        read().some((r) => !r.taskId && conflict(r.launch))
      )
        throw new UnsentOperation('Check the existing task before starting another.');
      command = launch.parse(input);
      reviewing.set(command.launchId, command);
      persist();
    });
  } catch (error) {
    if (command) {
      reviewing.delete(command.launchId);
      if (error instanceof MissingTaskReceipt) update([...read(), { launch: command }]);
      else persist();
    }
    throw error;
  }
}

// Clear the lookup only once the original screen has taken the result.
export function acknowledgeTask(job: MarketJob) {
  if (job.launchId && reviewing.delete(job.launchId)) persist();
}

// The original screen may disappear after dispatch, including while
// post-write queries refresh. Keep the verified task and its exact launch
// together in this tab, not the request body or a second launch action.
export function retainTask(job: MarketJob) {
  const reference = launch.parse(job);
  reviewing.delete(reference.launchId);
  update([
    ...read().filter((r) => r.launch.launchId !== reference.launchId),
    { launch: reference, taskId: job.id },
  ]);
}

export function foundTask(id: string, taskId: string) {
  update(read().map((r) => (r.launch.launchId === id ? { ...r, taskId } : r)));
}

export function dismissTask(id: string) {
  update(read().filter((r) => r.launch.launchId !== id));
}

function subscribe(fn: () => void) {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

export function useTaskReceipts() {
  return useSyncExternalStore(subscribe, read, () => empty);
}

export function useLaunchBlocked(kind: TaskLaunch['kind'], ...series: MarketSeries[]) {
  return useTaskReceipts().some(
    (r) =>
      !r.taskId && r.launch.kind === kind && series.some((s) => sameSeries(s, r.launch.window)),
  );
}
