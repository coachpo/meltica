'use client';
import { useLayoutEffect, useRef, useState } from 'react';
import { bindAccess } from '@/lib/api/http';
import { UnsentOperation } from '@/lib/api/errors';

const route = () => window.location.pathname + window.location.search;

// A ticket belongs to this mounted review, not its URL or the current
// bearer value. Back then Forward, or clearing then restoring the same
// token, cannot make a retired ticket valid again.
export function useReviewScope() {
  const epoch = useRef<symbol | null>(null);
  const [left, leave] = useState(false);
  useLayoutEffect(() => {
    let address = route();
    epoch.current = Symbol();
    function retire() {
      epoch.current = Symbol();
      leave(true);
    }
    function navigate() {
      if (address === route()) return;
      address = route();
      retire();
    }
    window.addEventListener('popstate', navigate);
    window.addEventListener('pagehide', retire);
    return () => {
      epoch.current = null;
      window.removeEventListener('pagehide', retire);
      window.removeEventListener('popstate', navigate);
    };
  }, []);
  function capture() {
    const started = epoch.current;
    const address = route();
    const sameAccess = bindAccess();
    const active = () => started !== null && started === epoch.current && address === route();
    return {
      active,
      beforeSend() {
        if (!active())
          throw new UnsentOperation('This review has closed. Review the action again.');
        sameAccess();
      },
    };
  }
  return { left, capture };
}
