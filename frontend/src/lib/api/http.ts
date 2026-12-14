import { z } from 'zod';
import type { ApiErrorPayload, ContextStatus } from '@/lib/types';
import { readDocument } from '../document';
import { decodeUtf8, readUtf8 } from '../utf8';
import { errorPayloadSchema, contextStatusSchema } from './schemas';
import { ApiError, UnsentOperation, StrategyValidationError, isUnverifiedContext } from './errors';

const DEFAULT_TIMEOUT_MS = 8000;
export const API_BASE_URL = process.env.NEXT_PUBLIC_API_URL ?? 'http://127.0.0.1:8880';

// The write token belongs to this tab, not the public Next.js bundle, a
// persisted browser store, a query key or the shared server-side module.
let controlToken = '';
let accessVersion = 0;
type AccessLoss = 'unauthorized' | 'disabled';
const expired = new Set<(reason: AccessLoss) => void>();

type UnverifiedListener = (status: ContextStatus) => void;
const uncertain = new Set<UnverifiedListener>();
export function reportUnverifiedContext(status: ContextStatus) {
  for (const listener of uncertain) listener(status);
}

// Direct reads during an export or a preflight can discover a lost
// commit before the next status poll.
export function onContextUnverified(listener: UnverifiedListener) {
  uncertain.add(listener);
  return () => {
    uncertain.delete(listener);
  };
}

export function onControlTokenRejected(revoke: (reason: AccessLoss) => void) {
  expired.add(revoke);
  return () => {
    expired.delete(revoke);
  };
}

export function setControlToken(token: string): void {
  if (typeof window !== 'undefined') {
    accessVersion++;
    controlToken = token.trim();
  }
}

// A review may await several public reads before its first authenticated
// request. Even clearing and restoring the same token invalidates that chain.
export function bindAccess() {
  const version = accessVersion;
  return () => {
    if (version !== accessVersion)
      throw new UnsentOperation('Access changed. Review the action again.');
  };
}

type HttpMethod = 'GET' | 'POST' | 'PUT' | 'DELETE' | 'HEAD';

type SearchParamValue =
  | string
  | number
  | boolean
  | null
  | undefined
  | Array<string | number | boolean | null | undefined>;

export interface BaseRequestOptions {
  path: string;
  // Synchronous pre-dispatch check only. Never link the review lifetime
  // to the signal of a request already handed to fetch.
  beforeSend?: () => void;
  authenticatedRead?: boolean;
  expectedStatus?: number;
  // Validate a typed rejection before the generic schema can strip fields.
  errorSchemas?: Partial<Record<number, z.ZodType<ApiErrorPayload>>>;
  method?: HttpMethod;
  searchParams?: Record<string, SearchParamValue>;
  signal?: AbortSignal;
  headers?: HeadersInit;
  timeoutMs?: number | null;
}

interface DocumentRequest<Media extends string> extends BaseRequestOptions {
  body?: unknown;
  // Opt into application/gzip in addition to the stated media type.
  // HTTP Content-Encoding is handled transparently by fetch.
  gzipFor?: Media;
}

export interface JsonRequestOptions<
  TSchema extends z.ZodTypeAny | undefined = z.ZodTypeAny,
> extends DocumentRequest<'application/json'> {
  schema?: TSchema;
  // Check original numeric literals before reading a policy or backup.
  controlDocument?: boolean;
}

export type TextRequestOptions = DocumentRequest<'application/x-ndjson'>;

export interface HttpClient {
  request(options: BaseRequestOptions & { body?: unknown }): Promise<Response>;
  requestJson<TSchema extends z.ZodTypeAny>(
    options: JsonRequestOptions<TSchema> & { schema: TSchema },
  ): Promise<z.infer<TSchema>>;
  requestJson(options: JsonRequestOptions<undefined> & { schema?: undefined }): Promise<void>;
  requestJson<TSchema extends z.ZodTypeAny | undefined>(
    options: JsonRequestOptions<TSchema>,
  ): Promise<TSchema extends z.ZodTypeAny ? z.infer<TSchema> : void>;
  requestText(options: TextRequestOptions): Promise<string>;
}

type TelemetryHeadersProvider =
  | (() => HeadersInit | null | undefined | Promise<HeadersInit | null | undefined>)
  | null
  | undefined;

export interface HttpClientConfig {
  baseURL?: string;
  timeoutMs?: number;
  defaultHeaders?: HeadersInit;
  authToken?: string | (() => string) | null;
  telemetryHeaders?: TelemetryHeadersProvider;
  fetchImplementation?: typeof fetch;
  onUnauthorized?: (reason: AccessLoss) => void;
  onContextUnverified?: UnverifiedListener;
}

const defaultTelemetryHeaders: NonNullable<TelemetryHeadersProvider> = () => ({
  'x-meltica-request-id': generateRequestId(),
});

export function createHttpClient(config: HttpClientConfig = {}): HttpClient {
  const baseURL = config.baseURL ?? API_BASE_URL;
  const timeoutMs = config.timeoutMs ?? DEFAULT_TIMEOUT_MS;
  const defaultHeaders = new Headers(config.defaultHeaders);
  const telemetryProvider =
    config.telemetryHeaders === undefined ? defaultTelemetryHeaders : config.telemetryHeaders;

  async function sendRequest<T>(
    options: BaseRequestOptions & { body?: unknown },
    consume: (response: Response, signal?: AbortSignal) => Promise<T>,
  ): Promise<T> {
    const {
      path,
      method = 'GET',
      body,
      searchParams,
      signal,
      headers,
      timeoutMs: perRequestTimeout,
    } = options;
    const url = buildURL(baseURL, path, searchParams);
    const generation = accessVersion;
    const requestHeaders = new Headers(defaultHeaders);
    if (
      (options.authenticatedRead || (method !== 'GET' && method !== 'HEAD')) &&
      !requestHeaders.has('Authorization')
    ) {
      const token = (
        typeof config.authToken === 'function' ? config.authToken() : config.authToken
      )?.trim();
      if (token) requestHeaders.set('Authorization', `Bearer ${token}`);
    }
    const telemetry = await telemetryProvider?.();
    if (
      generation !== accessVersion &&
      (options.authenticatedRead || (method !== 'GET' && method !== 'HEAD'))
    )
      throw new UnsentOperation('Access changed. Review the action again.');
    mergeHeaders(requestHeaders, telemetry);
    mergeHeaders(requestHeaders, headers);
    prepareHeaders(requestHeaders, body);

    const { signal: resolvedSignal, cleanup } = createRequestSignal(
      perRequestTimeout === undefined ? timeoutMs : perRequestTimeout,
      signal,
    );

    const revoke = (reason: AccessLoss) => {
      // A late rejection must not clear a replacement token.
      const current =
        typeof config.authToken === 'function' ? config.authToken() : config.authToken;
      if (
        generation === accessVersion &&
        current &&
        requestHeaders.get('Authorization') === 'Bearer ' + current
      )
        config.onUnauthorized?.(reason);
    };
    try {
      options.beforeSend?.();
      const response = await (config.fetchImplementation ?? fetch)(url, {
        redirect: 'error',
        cache: 'no-store',
        method,
        signal: resolvedSignal,
        headers: requestHeaders,
        body: serializeBody(method, body),
      });
      if (response.status === 401) revoke('unauthorized');
      if (!response.ok) {
        await handleError(response, options.errorSchemas?.[response.status]);
      }
      if (options.expectedStatus !== undefined && response.status !== options.expectedStatus)
        throw new ApiError('Unexpected gateway status', { status: response.status });
      return await consume(response, resolvedSignal);
    } catch (error) {
      if (error instanceof ApiError && config.onContextUnverified) {
        const payload = error.payload;
        if (isUnverifiedContext(error)) {
          if (payload?.error === 'context_restore_unverified')
            config.onContextUnverified({ contextState: 'restore_unverified' });
          else {
            const status = contextStatusSchema.safeParse(payload?.details);
            config.onContextUnverified(
              status.success && status.data.contextState === 'change_unverified'
                ? status.data
                : { contextState: 'change_unverified' },
            );
          }
        } else if (error.status === 409 && payload?.error === 'refresh_incomplete') {
          const status = contextStatusSchema.safeParse(payload.details?.context);
          if (status.success && status.data.contextState !== 'ready')
            config.onContextUnverified(status.data);
        }
      }
      // Only a protected read can establish that the gateway has
      // disabled authentication. Ordinary permission denials are local.
      if (
        method === 'GET' &&
        options.authenticatedRead &&
        error instanceof ApiError &&
        error.status === 403 &&
        (error.payload?.error === 'transfer access disabled' ||
          error.payload?.error ===
            'configure gateway authentication before managing strategy sources' ||
          error.payload?.error === 'configure gateway authentication before viewing Git source' ||
          error.payload?.error ===
            'configure gateway authentication before viewing the order journal')
      )
        revoke('disabled');
      throw normalizeFetchError(error, resolvedSignal);
    } finally {
      cleanup();
    }
  }

  function sendDocument<T>(
    options: DocumentRequest<string>,
    format: 'json' | 'raw',
    consume: (text: string, status: number) => T,
  ) {
    const media = typeof DecompressionStream === 'function' && options.gzipFor;
    if (media) {
      const headers = new Headers(options.headers);
      headers.set('Accept', 'application/gzip, ' + media);
      options = { ...options, headers };
    }
    return sendRequest(options, async (response, signal) => {
      const compressed =
        media &&
        response.headers.get('Content-Type')?.split(';', 1)[0].trim().toLowerCase() ===
          'application/gzip';
      const text = compressed
        ? await readCompressed(response, format, signal)
        : await readUtf8(response, format);
      return consume(text, response.status);
    });
  }

  function requestJson<TSchema extends z.ZodTypeAny>(
    options: JsonRequestOptions<TSchema> & { schema: TSchema },
  ): Promise<z.infer<TSchema>>;
  function requestJson(
    options: JsonRequestOptions<undefined> & { schema?: undefined },
  ): Promise<void>;
  async function requestJson<TSchema extends z.ZodTypeAny | undefined>(
    options: JsonRequestOptions<TSchema>,
  ): Promise<TSchema extends z.ZodTypeAny ? z.infer<TSchema> : void> {
    const data = await sendDocument(options, 'json', (text, status) =>
      parseJSON(text, status, options.controlDocument),
    );
    if (!options.schema) {
      return undefined as TSchema extends z.ZodTypeAny ? z.infer<TSchema> : void;
    }
    return options.schema.parse(data) as TSchema extends z.ZodTypeAny ? z.infer<TSchema> : void;
  }

  async function requestText(options: TextRequestOptions): Promise<string> {
    return sendDocument(options, 'raw', (text) => text);
  }

  return {
    request: (options) => sendRequest(options, async (response) => response),
    requestJson,
    requestText,
  };
}

function buildURL(baseURL: string, path: string, params?: Record<string, SearchParamValue>): URL {
  const base = new URL(baseURL);
  if (
    !['http:', 'https:'].includes(base.protocol) ||
    base.username ||
    base.password ||
    base.search ||
    base.hash
  ) {
    throw new ApiError('Invalid gateway base URL');
  }
  if (path.startsWith('//') || path.includes('\\'))
    throw new ApiError('Invalid gateway request path');
  const url = new URL(`${base.href.replace(/\/$/, '')}/${path.replace(/^\//, '')}`);
  if (url.origin !== base.origin) throw new ApiError('Invalid gateway request origin');
  if (!params) {
    return url;
  }
  Object.entries(params).forEach(([key, value]) => {
    if (value === undefined || value === null) {
      return;
    }
    if (Array.isArray(value)) {
      value.forEach((entry) => {
        if (entry === undefined || entry === null) {
          return;
        }
        url.searchParams.append(key, formatSearchValue(entry));
      });
      return;
    }
    url.searchParams.set(key, formatSearchValue(value));
  });
  return url;
}

function formatSearchValue(value: string | number | boolean): string {
  if (typeof value === 'boolean') {
    return value ? 'true' : 'false';
  }
  return String(value);
}

function mergeHeaders(target: Headers, value?: HeadersInit | null): void {
  if (!value) {
    return;
  }
  new Headers(value).forEach((headerValue, headerKey) => {
    target.set(headerKey, headerValue);
  });
}

function prepareHeaders(headers: Headers, body: unknown): void {
  if (body === undefined || body instanceof FormData) {
    return;
  }
  if (!headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
}

function serializeBody(method: HttpMethod, body: unknown): BodyInit | undefined {
  if (body === undefined || method === 'GET' || method === 'HEAD') {
    return undefined;
  }
  if (body instanceof FormData || typeof body === 'string' || body instanceof Blob) {
    return body as BodyInit;
  }
  return JSON.stringify(body);
}

function createRequestSignal(timeoutMs?: number | null, upstream?: AbortSignal) {
  if ((!timeoutMs || timeoutMs <= 0) && !upstream) {
    return { signal: undefined, cleanup: () => {} } as const;
  }
  if (!timeoutMs || timeoutMs <= 0) {
    return {
      signal: upstream,
      cleanup: () => {},
    } as const;
  }
  const controller = new AbortController();
  const timeoutId = setTimeout(() => {
    controller.abort(new Error(`Request timed out after ${timeoutMs}ms`));
  }, timeoutMs);

  const forwardAbort = () => {
    controller.abort(upstream?.reason ?? new Error('Request aborted'));
  };
  if (upstream) {
    if (upstream.aborted) {
      controller.abort(upstream.reason);
    } else {
      upstream.addEventListener('abort', forwardAbort, { once: true });
    }
  }

  const cleanup = () => {
    clearTimeout(timeoutId);
    if (upstream) {
      upstream.removeEventListener('abort', forwardAbort);
    }
  };

  return { signal: controller.signal, cleanup } as const;
}

async function handleError(
  response: Response,
  schema: z.ZodType<ApiErrorPayload> = errorPayloadSchema,
): Promise<never> {
  // A contradictory or truncated error document cannot establish rejection.
  // Keep the HTTP status (in particular 401), never the damaged payload.
  const payload = await readUtf8(response, 'json')
    .then(readDocument)
    .catch(() => undefined);
  const result = schema.safeParse(payload);
  const parsed = result.success ? result.data : null;
  if (response.status === 401) {
    throw new ApiError('Authentication required. Set or replace the gateway token in Access.', {
      status: 401,
      payload: parsed,
    });
  }
  if (response.status === 422 && parsed?.error === 'strategy_validation_failed') {
    const message =
      parsed.message && parsed.message.trim().length > 0
        ? parsed.message
        : 'Strategy validation failed';
    throw new StrategyValidationError(message, {
      response: parsed,
      diagnostics: parsed.diagnostics ?? [],
    });
  }
  const message =
    parsed?.message && parsed.message.trim().length > 0
      ? parsed.message
      : parsed?.error && parsed.error.trim().length > 0
        ? parsed.error
        : `Request failed with status ${response.status}`;
  throw new ApiError(message, { status: response.status, payload: parsed });
}

async function readCompressed(response: Response, format: 'raw' | 'json', signal?: AbortSignal) {
  let bytes: ArrayBuffer;
  try {
    if (!response.body) throw new Error('Missing compressed body');
    const stream = response.body.pipeThrough(new DecompressionStream('gzip'), { signal });
    bytes = await new Response(stream).arrayBuffer();
  } catch (cause) {
    throw new Error('Unable to read the compressed response.', { cause });
  }
  // A queued response may finish after the fetch has already closed.
  signal?.throwIfAborted();
  return decodeUtf8(bytes, format);
}

function parseJSON(text: string, status: number, controlDocument = false): unknown {
  if (!text) {
    return undefined;
  }
  if (controlDocument) return readDocument(text);
  try {
    return JSON.parse(text) as unknown;
  } catch {
    throw new ApiError('Invalid JSON response', { status });
  }
}

const defaultClient = createHttpClient({
  authToken: () => controlToken,
  onContextUnverified: reportUnverifiedContext,
  onUnauthorized(reason) {
    setControlToken('');
    for (const revoke of expired) revoke(reason);
  },
});

export const requestJson = defaultClient.requestJson;
export const requestText = defaultClient.requestText;

function generateRequestId(): string {
  const globalCrypto = typeof globalThis !== 'undefined' ? globalThis.crypto : undefined;
  if (globalCrypto && typeof globalCrypto.randomUUID === 'function') {
    return globalCrypto.randomUUID();
  }
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

function normalizeFetchError(error: unknown, signal?: AbortSignal): ApiError {
  if (error instanceof ApiError) {
    return error;
  }

  if (signal?.aborted || isAbortError(error)) {
    const reason = extractAbortReason(signal);
    const message = reason ?? 'Request was cancelled';
    return new ApiError(message, { cause: error });
  }

  if (error instanceof Error) {
    return new ApiError(error.message || 'Network request failed', { cause: error });
  }

  return new ApiError('Network request failed', { cause: error });
}

function isAbortError(error: unknown): error is DOMException {
  return error instanceof DOMException && error.name === 'AbortError';
}

function extractAbortReason(signal?: AbortSignal): string | undefined {
  const reason = signal?.reason;
  if (!reason) {
    return undefined;
  }
  if (typeof reason === 'string') {
    return reason;
  }
  if (reason instanceof Error) {
    return reason.message;
  }
  return undefined;
}
