'use client';
import { useLayoutEffect } from 'react';

// The project's TypeScript DOM library predates the Navigation API.
type HistoryNavigation = EventTarget & { currentEntry?: { url?: string } };
type Traversal = Event & {
  navigationType: string;
  destination: { sameDocument: boolean };
  hashChange: boolean;
};

function currentHistory() {
  if (typeof window === 'undefined') return;
  const api = (window as Window & { navigation?: HistoryNavigation }).navigation;
  // Some engines expose an entry belonging to the previous route after
  // pushState. Never try to cancel or replay a different navigation.
  if (api?.currentEntry?.url === window.location.href) return api;
}

export function useLeaveWarning(dirty: boolean, busy: boolean, message: string) {
  const history = dirty && !busy ? currentHistory() : undefined;
  useLayoutEffect(() => {
    if (!dirty) return;
    function warn(event: BeforeUnloadEvent) {
      event.preventDefault();
      event.returnValue = true;
    }
    function traverse(event: Event) {
      const move = event as Traversal;
      if (
        move.navigationType !== 'traverse' ||
        !move.destination.sameDocument ||
        move.hashChange ||
        !move.cancelable ||
        move.defaultPrevented ||
        currentHistory() !== history
      )
        return;
      // This prompt must finish during the browser's cancelable event.
      // Let the browser handle all other traversals without a history trap.
      if (!window.confirm(message)) move.preventDefault();
    }
    window.addEventListener('beforeunload', warn);
    history?.addEventListener('navigate', traverse);
    return () => {
      window.removeEventListener('beforeunload', warn);
      history?.removeEventListener('navigate', traverse);
    };
  }, [dirty, history, message]);
  return dirty && !busy && !history;
}
