import { HttpResponse } from 'msw';

const invalid = (error: string) => HttpResponse.json({ status: 'error', error }, { status: 400 });

// Journals reject invalid page bounds. Recent histories instead cap the limit
// and report only how many records were returned.
export function journalPage(
  request: Request,
  key: 'orders' | 'executions' | 'transfers',
  rows: object[],
) {
  const params = new URL(request.url).searchParams;
  const limit = Number(params.get('limit') || (key === 'transfers' ? 25 : 50));
  const offset = Number(params.get('offset') || 0);
  if (
    !Number.isInteger(limit) ||
    limit < 1 ||
    limit > 200 ||
    !Number.isInteger(offset) ||
    offset < 0 ||
    offset > 2147483647
  )
    return invalid('invalid page bounds');
  return HttpResponse.json({
    [key]: rows.slice(offset, offset + limit),
    offset,
    more: offset + limit < rows.length,
  });
}

export function recentHistory(
  request: Request,
  key: 'orders' | 'executions' | 'balances',
  rows: object[],
) {
  const raw = new URL(request.url).searchParams.get('limit')?.trim();
  const limit = Number(raw || (key === 'orders' ? 50 : 100));
  if (!Number.isInteger(limit) || limit <= 0) return invalid('invalid limit');
  const records = rows.slice(0, Math.min(500, limit));
  return HttpResponse.json({ [key]: records, count: records.length });
}
