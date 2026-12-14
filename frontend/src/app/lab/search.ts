import type { SimulationSearch } from '@/lib/types';

export const runStates = [
  'active',
  'starting',
  'waiting',
  'running',
  'pricing',
  'suspended',
  'stale',
  'settling',
  'saving',
  'complete',
  'stopped',
  'halted',
  'partial',
  'failed',
] as const satisfies readonly SimulationSearch['state'][];
const sortFields = ['started', 'market', 'strategy', 'fills'] as const;
const sources = ['paper', 'backtest'] as const;
const pageSizes = [10, 25, 50, 100];

// mode opens the composer. The index uses source so that a pasted
// history URL cannot unintentionally open a new paper session form.
export function readSelection(params: Pick<URLSearchParams, 'get'>): SimulationSearch {
  const offset = Number(params.get('offset'));
  const sort = sortFields.find((value) => value === params.get('sort'));
  return {
    q: params.get('q')?.trim() || undefined,
    mode: sources.find((value) => value === params.get('source')),
    state: runStates.find((value) => value === params.get('state')),
    limit: pageSizes.find((value) => value === Number(params.get('limit'))) ?? 10,
    offset: Number.isInteger(offset) && offset > 0 && offset <= 2147483647 ? offset : 0,
    sort,
    direction: sort ? (params.get('direction') === 'asc' ? 'asc' : 'desc') : undefined,
  };
}

export function runHistoryHref(search: SimulationSearch, id?: string) {
  const params = new URLSearchParams();
  if (id) params.set('run', id);
  if (search.q) params.set('q', search.q);
  if (search.mode) params.set('source', search.mode);
  if (search.state) params.set('state', search.state);
  if (search.sort) {
    params.set('sort', search.sort);
    params.set('direction', search.direction ?? 'desc');
  }
  if (search.limit && search.limit !== 10) params.set('limit', String(search.limit));
  if (search.offset) params.set('offset', String(search.offset));
  return '/lab' + (params.size ? '?' + params : '');
}
