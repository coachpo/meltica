'use client';

import { useSyncExternalStore } from 'react';

// Each streamed boundary hydrates independently. A page-level "ready"
// flag can enable a form before its own submit handler is attached.
const subscribe = () => () => {};
const hydrated = () => true;
const preview = () => false;

export function useHydrated() {
  return useSyncExternalStore(subscribe, hydrated, preview);
}
