import { ZodError } from 'zod';
import { ApiError } from './api/errors';

export const unavailable = 'Not reported';

// HTML and native option captions collapse ASCII whitespace. Show an
// unambiguous quoted form for these operator-assigned names, never for
// exchange IDs or wire values. Quoting also protects list delimiters.
export function resourceLabel(value: string) {
  if (!/ {2}|[^\S ]|[",]|^ | $/u.test(value)) return value;
  return JSON.stringify(value).replace(/ {2,}|[^\S ]/gu, (run) =>
    Array.from(run, (c) => '\\u' + c.charCodeAt(0).toString(16).padStart(4, '0')).join(''),
  );
}

export function literal(value: unknown): string {
  if (value === undefined) return unavailable;
  if (value === '') return 'Empty string';
  if (typeof value === 'string') return value;
  return JSON.stringify(value);
}

export function asDate(value: string | number | undefined) {
  if (value === undefined || String(value).startsWith('0001-01-01T')) return;
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? undefined : date.toISOString();
}

export function errorText(error: unknown) {
  if (error instanceof ZodError) {
    const field = error.issues[0]?.path.join('.');
    return `The gateway returned incomplete or unexpected data${field ? ' at ' + field : ''}. Check the API version and retry.`;
  }
  if (error instanceof ApiError) {
    if (error.status === 403 && error.payload?.error === 'origin not allowed')
      return 'This origin is not allowed. Check the console address in the gateway configuration.';
    if (error.status === 413)
      return 'The request exceeds the 1 MiB gateway limit. Reduce the payload before retrying.';
    if (!error.status && /^Failed to fetch$|NetworkError|Load failed/i.test(error.message))
      return 'Cannot reach the gateway. Check the address and connection.';
  }
  if (error instanceof Error && error.message.trim()) return error.message;
  return typeof error === 'string' && error.trim()
    ? error
    : 'Request failed. Check the gateway and retry.';
}

export function originOrdersHref(origin: string) {
  return '/orders?' + new URLSearchParams({ origin, state: 'all' });
}

export function instanceHref(
  id: string,
  { origin, tab, order }: { origin?: string; tab?: string; order?: string } = {},
) {
  const params = new URLSearchParams({ instance: id });
  if (origin) params.set('origin', origin);
  if (tab) params.set('tab', tab);
  if (order) params.set('order', order);
  return '/instances?' + params;
}

export function connectionHref(provider: string, tab?: string) {
  return '/connections?' + new URLSearchParams({ provider, ...(tab ? { tab } : {}) });
}

export function usageHref(name: string, hash: string) {
  return '/library?' + new URLSearchParams({ usage: name + '@' + hash });
}

export function shortHash(hash: string) {
  return hash.replace(/^sha256:/, '').slice(0, 12);
}

export function downloadJSON(payload: unknown, baseName: string) {
  downloadText(JSON.stringify(payload, null, 2) + '\n', baseName, 'json', 'application/json');
}

export function downloadText(content: string, baseName: string, extension: string, type: string) {
  const blob = new Blob([content], { type });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = baseName + '-' + new Date().toISOString().replaceAll(':', '-') + '.' + extension;
  a.click();
  // Let the browser open the URL before releasing its backing store.
  window.setTimeout(() => URL.revokeObjectURL(url), 30_000);
}

export const requestLimit = 1024 * 1024;
export const bytes = (value: string) => new TextEncoder().encode(value).length;
