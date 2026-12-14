import { gzipSync } from 'node:zlib';
import { describe, expect, it, vi } from 'vitest';

import { createHttpClient, requestJson, setControlToken, onControlTokenRejected } from './http';
import { extractUsageConflictDetails, StrategyValidationError } from './errors';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';

describe('createHttpClient auth headers', () => {
  it('attaches configured bearer token to requests', async () => {
    const fetchImplementation = vi.fn().mockResolvedValue(new Response('{}', { status: 200 }));
    const client = createHttpClient({
      baseURL: 'http://localhost:8880',
      authToken: 'control-token',
      telemetryHeaders: null,
      fetchImplementation,
    });

    await client.request({ path: '/providers', method: 'POST', body: {} });

    const init = fetchImplementation.mock.calls[0]?.[1] as RequestInit;
    expect(new Headers(init.headers).get('Authorization')).toBe('Bearer control-token');
  });

  it('keeps explicit Authorization header when supplied', async () => {
    const fetchImplementation = vi.fn().mockResolvedValue(new Response('{}', { status: 200 }));
    const client = createHttpClient({
      baseURL: 'http://localhost:8880',
      authToken: 'control-token',
      defaultHeaders: { Authorization: 'Bearer explicit-token' },
      telemetryHeaders: null,
      fetchImplementation,
    });

    await client.request({ path: '/providers', method: 'POST', body: {} });

    const init = fetchImplementation.mock.calls[0]?.[1] as RequestInit;
    expect(new Headers(init.headers).get('Authorization')).toBe('Bearer explicit-token');
  });
});

it('scopes the tab token to gateway writes and discards it immediately when cleared', async () => {
  const authorizations: (string | null)[] = [];
  server.use(
    http.all('http://127.0.0.1:8880/probe', ({ request }) => {
      authorizations.push(request.headers.get('Authorization'));
      return HttpResponse.json({});
    }),
  );
  setControlToken('test-tab');
  try {
    await requestJson({ path: '/probe' });
    await requestJson({ path: '/probe', method: 'PUT', body: {} });
    expect(JSON.stringify(window.localStorage)).not.toContain('test-tab');
    expect(JSON.stringify(window.sessionStorage)).not.toContain('test-tab');
  } finally {
    setControlToken('');
  }
  await requestJson({ path: '/probe', method: 'DELETE' });
  expect(authorizations).toEqual([null, 'Bearer test-tab', null]);
});

it('does not send credentials to an unexpected origin and preserves the gateway base path', async () => {
  const send = vi.fn().mockResolvedValue(new Response('{}'));
  const client = createHttpClient({
    baseURL: 'https://console.example/gateway/',
    authToken: 'test',
    fetchImplementation: send,
  });
  await expect(client.request({ method: 'POST', path: '//other.example/' })).rejects.toThrow();
  expect(send).not.toHaveBeenCalled();
  await client.request({ method: 'POST', path: '/strategy/instances' });
  expect(send.mock.calls[0][0].href).toBe('https://console.example/gateway/strategy/instances');
  expect(send.mock.calls[0][1].redirect).toBe('error');
});

it('preserves diagnostics and blocked instance IDs across the transport boundary', async () => {
  const diagnostics = [{ stage: 'compile', line: 12, message: 'Unexpected token' }];
  const send = vi
    .fn()
    .mockResolvedValueOnce(
      new Response(JSON.stringify({ error: 'strategy_validation_failed', diagnostics }), {
        status: 422,
      }),
    )
    .mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          error: 'strategy_revision_in_use',
          message: 'blocked',
          details: { selector: 'noop', usage: { instances: ['stopped', 'running'], count: 2 } },
        }),
        { status: 409 },
      ),
    )
    .mockResolvedValueOnce(new Response('{}', { status: 401 }));
  const client = createHttpClient({ fetchImplementation: send });
  const result = await client.request({ path: '/module' }).catch((error: unknown) => error);
  expect(result).toBeInstanceOf(StrategyValidationError);
  expect(result).toMatchObject({ diagnostics, status: 422 });
  const conflict = await client.request({ path: '/module' }).catch((error: unknown) => error);
  expect(extractUsageConflictDetails(conflict)).toEqual({
    selector: 'noop',
    instances: ['stopped', 'running'],
    count: 2,
  });
  await expect(client.request({ path: '/module' })).rejects.toMatchObject({
    status: 401,
    message: expect.stringContaining('Access'),
  });
});

it('keeps cancellation active while reading the body', async () => {
  const abort = new AbortController();
  const client = createHttpClient({
    fetchImplementation: async (_, options) => {
      const response = new Response('body');
      response.arrayBuffer = () =>
        new Promise((_, reject) => {
          options?.signal?.addEventListener('abort', () =>
            reject(new DOMException('Aborted', 'AbortError')),
          );
          abort.abort(new Error('Body canceled'));
        });
      return response;
    },
  });
  await expect(client.requestText({ path: '/source', signal: abort.signal })).rejects.toThrow(
    'Body canceled',
  );
});

it('retains the request cancellation reason while decompressing JSON', async () => {
  const cancel = new AbortController();
  const client = createHttpClient({
    fetchImplementation: async (_, options) => {
      const body = new ReadableStream<Uint8Array>(
        {
          start(controller) {
            options?.signal?.addEventListener('abort', () =>
              controller.error(options.signal?.reason),
            );
          },
          pull() {
            cancel.abort(new Error('Report closed'));
          },
        },
        { highWaterMark: 0 },
      );
      return new Response(body, { headers: { 'Content-Type': 'application/gzip' } });
    },
  });
  await expect(
    client.requestJson({
      path: '/simulations/report',
      signal: cancel.signal,
      gzipFor: 'application/json',
    }),
  ).rejects.toThrow('Report closed');
});

it('discards a buffered compressed reply if the request closes during decompression', async () => {
  const cancel = new AbortController();
  const client = createHttpClient({
    fetchImplementation: async () => {
      // The response can already have its complete bytes queued when the
      // caller leaves. Fetch can no longer signal a body read failure.
      const body = new ReadableStream<Uint8Array>(
        {
          pull(controller) {
            controller.enqueue(gzipSync('{"state":"complete"}'));
            controller.close();
            cancel.abort(new Error('Stopped reading the report'));
          },
        },
        { highWaterMark: 0 },
      );
      return new Response(body, { headers: { 'Content-Type': 'application/gzip' } });
    },
  });
  await expect(
    client.requestJson({
      path: '/simulations/report',
      signal: cancel.signal,
      gzipFor: 'application/json',
    }),
  ).rejects.toThrow('Stopped reading the report');
});

it('revokes private access on a matching 401, not on forbidden or a late rejection for another token', async () => {
  const expired = vi.fn();
  const stop = onControlTokenRejected(expired);
  const auth: (string | null)[] = [];
  server.use(
    http.get('http://127.0.0.1:8880/private/:event', ({ request, params }) => {
      auth.push(request.headers.get('authorization'));
      if (params.event === 'late') setControlToken('test-new');
      return HttpResponse.json({}, { status: params.event === 'forbidden' ? 403 : 401 });
    }),
  );
  const query = (event: string) =>
    requestJson({ path: '/private/' + event, authenticatedRead: true });
  try {
    setControlToken('test-old');
    await expect(query('late')).rejects.toMatchObject({ status: 401 });
    await expect(query('forbidden')).rejects.toMatchObject({ status: 403 });
    expect(expired).not.toHaveBeenCalled();
    await expect(query('current')).rejects.toMatchObject({ status: 401 });
    expect(expired).toHaveBeenCalledTimes(1);
    await expect(query('next')).rejects.toMatchObject({ status: 401 });
    expect(auth).toEqual(['Bearer test-old', 'Bearer test-new', 'Bearer test-new', null]);
  } finally {
    stop();
    setControlToken('');
  }
});

it.each([
  'transfer access disabled',
  'configure gateway authentication before viewing the order journal',
])('clears private access for an explicit disabled history response: %s', async (error) => {
  const expired = vi.fn();
  const stop = onControlTokenRejected(expired);
  const reject = () => HttpResponse.json({ error }, { status: 403 });
  server.use(
    http.get('http://127.0.0.1:8880/restart', reject),
    http.post('http://127.0.0.1:8880/restart', reject),
  );
  try {
    setControlToken('test-tab');
    await expect(requestJson({ path: '/restart', method: 'POST' })).rejects.toMatchObject({
      status: 403,
    });
    await expect(requestJson({ path: '/restart' })).rejects.toMatchObject({ status: 403 });
    expect(expired).not.toHaveBeenCalled();
    await expect(requestJson({ path: '/restart', authenticatedRead: true })).rejects.toMatchObject({
      status: 403,
    });
    expect(expired).toHaveBeenCalledWith('disabled');
  } finally {
    stop();
    setControlToken('');
  }
});
