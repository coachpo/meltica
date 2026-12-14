// The project's TypeScript DOM library predates the Navigation API.
type HistoryNavigation = EventTarget & {
  currentEntry?: { url?: string; key?: string };
  traverseTo?(
    key: string,
    options: { info: object },
  ): {
    committed: Promise<unknown>;
    finished: Promise<unknown>;
  };
};
type Traversal = Event & {
  navigationType: string;
  destination: { sameDocument: boolean; key?: string };
  hashChange: boolean;
  canIntercept: boolean;
  info?: unknown;
  signal: AbortSignal;
  intercept(options: { focusReset: 'manual'; scroll: 'manual'; handler?: () => void }): void;
};

function browserHistory() {
  if (typeof window !== 'undefined')
    return (window as Window & { navigation?: HistoryNavigation }).navigation;
}

export function currentHistory() {
  const api = browserHistory();
  // Some engines expose an entry belonging to the previous route after pushState.
  if (api && api.currentEntry?.url === window.location.href) return api;
}

const manual = { focusReset: 'manual', scroll: 'manual' } as const;

type ReturnTrip = {
  editor: string;
  token: object;
  settled: Promise<void>;
  finish: () => void;
};

// A document has one history cursor. The return must complete even if the
// editor re-renders or its warning is removed while the browser is moving.
let trip: ReturnTrip | undefined;
let heldKey: string | undefined;
const superseded = new WeakSet<object>();

// The address can transiently belong to the declined destination. Wait
// before checking a review, without changing its original URL or authority.
export async function waitForEditorReturn() {
  while (trip) await trip.settled;
}

function finish() {
  trip?.finish();
  trip = undefined;
}

export function installEditorHistory() {
  const api = browserHistory();
  if (!api?.traverseTo) return;

  api.addEventListener('navigate', (event) => {
    heldKey = undefined;
    const move = event as Traversal;
    if (!trip) {
      // Replacing a route does not cancel a queued traverseTo. If it
      // arrives late, keep the replacement, not the superseded editor.
      if (
        move.navigationType === 'traverse' &&
        move.destination.sameDocument &&
        move.cancelable &&
        typeof move.info === 'object' &&
        move.info !== null &&
        superseded.delete(move.info)
      )
        retainEntry(api, move);
      return;
    }
    if (move.info === trip.token && move.destination.key === trip.editor) {
      heldKey = trip.editor;
      move.intercept(manual);
      return;
    }
    if (move.navigationType === 'traverse' && move.destination.sameDocument && move.cancelable) {
      // Don't start another return from the intermediate entry.
      move.preventDefault();
      return;
    }
    superseded.add(trip.token);
    finish();
  });

  // Both popstates belong to the declined traversal, not the router or
  // review scopes. A browser can resolve finished before firing popstate.
  window.addEventListener(
    'popstate',
    (event) => {
      if (heldKey && api.currentEntry?.key === heldKey) event.stopImmediatePropagation();
      heldKey = undefined;
    },
    true,
  );
  window.addEventListener('pagehide', () => {
    heldKey = undefined;
    finish();
  });
}

function retainEntry(api: HistoryNavigation, move: Traversal) {
  const editor = api.currentEntry?.key;
  const via = move.destination.key;
  const traverseTo = api.traverseTo?.bind(api);
  if (!editor || !via || !move.canIntercept || !traverseTo) {
    move.preventDefault();
    return;
  }

  // In WebKit, preventDefault can leave the browser cursor on the
  // destination. Return to this exact entry without rewriting history.
  const token = {};
  const complete = () => {
    if (trip?.token === token) finish();
  };
  move.intercept({
    ...manual,
    handler() {
      move.signal.removeEventListener('abort', complete);
      if (trip?.token !== token) return;
      const { committed, finished } = traverseTo(editor, { info: token });
      Promise.all([committed, finished]).then(complete, () => {
        if (trip?.token !== token) return;
        heldKey = undefined;
        finish();
        // Return refused: deliver the actual destination to the app unless
        // another navigation superseded it.
        if (api.currentEntry?.key === via)
          window.dispatchEvent(new PopStateEvent('popstate', { state: window.history.state }));
      });
    },
  });
  let resolve!: () => void;
  const settled = new Promise<void>((end) => {
    resolve = end;
  });
  heldKey = via;
  trip = { editor, token, settled, finish: resolve };
  move.signal.addEventListener('abort', complete, { once: true });
}

export function guardTraversals(api: HistoryNavigation, message: string) {
  function traverse(event: Event) {
    const move = event as Traversal;
    if (
      trip ||
      move.navigationType !== 'traverse' ||
      !move.destination.sameDocument ||
      move.hashChange ||
      !move.cancelable ||
      move.defaultPrevented ||
      currentHistory() !== api
    )
      return;

    if (!window.confirm(message)) retainEntry(api, move);
  }

  api.addEventListener('navigate', traverse);
  return () => api.removeEventListener('navigate', traverse);
}
