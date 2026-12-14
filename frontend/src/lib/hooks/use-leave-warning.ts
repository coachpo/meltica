'use client';
import { useLayoutEffect } from 'react';
import { currentHistory, guardTraversals } from '@/lib/editor-history';

export function useLeaveWarning(dirty: boolean, busy: boolean, message: string) {
  const history = dirty && !busy ? currentHistory() : undefined;
  useLayoutEffect(() => {
    if (!dirty) return;
    function warn(event: BeforeUnloadEvent) {
      event.preventDefault();
      event.returnValue = true;
    }
    window.addEventListener('beforeunload', warn);
    const stop = history && guardTraversals(history, message);
    return () => {
      window.removeEventListener('beforeunload', warn);
      stop?.();
    };
  }, [dirty, history, message]);
  return dirty && !busy && !history;
}
