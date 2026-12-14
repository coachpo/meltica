'use client';
import { hashKey, useQueryClient, type QueryKey } from '@tanstack/react-query';
import { useCallback, useEffect, useState, useSyncExternalStore } from 'react';

// Timers may be throttled in hidden tabs. Refresh local expiry hints as
// soon as the operator returns; the gateway remains authoritative.
export function useClock(period = 10_000) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const tick = () => setNow(Date.now());
    const id = setInterval(tick, period);
    document.addEventListener('visibilitychange', tick);
    return () => {
      clearInterval(id);
      document.removeEventListener('visibilitychange', tick);
    };
  }, [period]);
  return now;
}

// Keep the label and the decisions based on the same response age.
// Returning to a cached screen can start with an already expired stamp.
export function useExpired(stamp: number, maxAge: number) {
  const deadline = stamp > 0 ? stamp + maxAge : 0;
  const subscribe = useCallback(
    (changed: () => void) => {
      if (!deadline) return () => {};
      let timer: number | undefined;
      function schedule() {
        const delay = deadline - Date.now();
        if (delay > 0) timer = window.setTimeout(update, Math.min(delay, 2_147_483_647));
      }
      function update() {
        window.clearTimeout(timer);
        changed();
        schedule();
      }
      schedule();
      document.addEventListener('visibilitychange', update);
      return () => {
        window.clearTimeout(timer);
        document.removeEventListener('visibilitychange', update);
      };
    },
    [deadline],
  );
  // The stamp itself can change to an already expired value between
  // timers. Read the current deadline, not the clock from a previous key.
  return useSyncExternalStore(
    subscribe,
    () => deadline > 0 && Date.now() >= deadline,
    () => false,
  );
}

type Snapshot = {
  dataUpdatedAt: number;
  fetchStatus: string;
  failureCount: number;
  error: unknown;
};
// Query staleTime schedules refetches; it is not the lifetime of a
// displayed reading. An explicit write invalidation revokes that reading
// immediately, even when it stayed in the cache while its view was closed.
export function useInvalidated(key: QueryKey) {
  const cache = useQueryClient().getQueryCache();
  const hash = hashKey(key);
  const subscribe = useCallback(
    (changed: () => void) =>
      cache.subscribe((event) => {
        if (
          event.query.queryHash === hash &&
          (event.type === 'updated' || event.type === 'removed' || event.type === 'added')
        )
          changed();
      }),
    [cache, hash],
  );
  return useSyncExternalStore(
    subscribe,
    () => cache.get(hash)?.state.isInvalidated === true,
    () => false,
  );
}

export function useSnapshotStale(query: Snapshot, maxAge: number, key: QueryKey) {
  const expired = useExpired(query.dataUpdatedAt, maxAge);
  const revoked = useInvalidated(key);
  return (
    expired || revoked || !!query.error || query.fetchStatus === 'paused' || query.failureCount > 0
  );
}
