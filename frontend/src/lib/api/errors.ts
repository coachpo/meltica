import type { ApiErrorPayload, StrategyDiagnostic, MarketWindow } from '@/lib/types';

interface ApiErrorOptions {
  status?: number;
  payload?: ApiErrorPayload | null;
  cause?: unknown;
}

export class ApiError extends Error {
  readonly status?: number;
  readonly payload: ApiErrorPayload | null;

  constructor(message: string, options: ApiErrorOptions = {}) {
    super(message, { cause: options.cause });
    this.name = 'ApiError';
    this.status = options.status;
    this.payload = options.payload ?? null;
  }
}

// The transport has not been called. This is categorically different
// from a failed response or a lost receipt.
export class UnsentOperation extends ApiError {
  constructor(message: string) {
    super(message, { status: 412 });
    this.name = 'UnsentOperation';
  }
}

// A checked, non-sensitive receipt for effects that already happened.
// Losing access invalidates approval; it cannot undo those effects.
export abstract class PartialOperationReceipt extends ApiError {}

export class StrategyValidationError extends ApiError {
  readonly response: ApiErrorPayload | null;
  readonly diagnostics: StrategyDiagnostic[];

  constructor(
    message: string,
    options: {
      response?: ApiErrorPayload | null;
      diagnostics?: StrategyDiagnostic[];
    } = {},
  ) {
    super(message, {
      status: 422,
      payload: options.response ?? null,
    });
    this.name = 'StrategyValidationError';
    this.response = options.response ?? null;
    this.diagnostics = options.diagnostics ?? this.response?.diagnostics ?? [];
  }
}

export function isApiError(error: unknown): error is ApiError {
  return error instanceof ApiError;
}

// No automatic resubmission: a timeout, invalid receipt or server error
// cannot establish whether the gateway already applied the command.
export class MissingOperationReceipt extends Error {
  constructor(message: string, cause: unknown) {
    super(message, { cause });
    this.name = 'MissingOperationReceipt';
  }
}

export interface TaskLaunch {
  launchId: string;
  kind: 'paper' | 'backtest' | 'record' | 'history';
  window: MarketWindow;
}

export class MissingTaskReceipt extends MissingOperationReceipt {
  constructor(
    readonly launch: TaskLaunch,
    cause: unknown,
  ) {
    super('Task start not confirmed', cause);
    this.name = 'MissingTaskReceipt';
  }
}

export class TransferCheckError extends Error {
  constructor(readonly problem: 'changed' | 'journal' | 'availability') {
    super('Transfer review failed: ' + problem);
  }
}

// Only a documented rejection before any side effect is safe to distinguish
// from a lost receipt. A generic 503 must still require recovery.
export function transferReviewProblem(error: unknown) {
  if (error instanceof TransferCheckError) return error.problem;
  if (!isApiError(error) || error.payload?.status !== 'error') return;
  const code = error.payload.error;
  if (error.status === 503 && code === 'transfer_review_unavailable') return 'journal';
  if (
    (error.status === 412 && code === 'transfer_review_changed') ||
    (error.status === 428 && code === 'transfer_review_required')
  )
    return 'changed';
}

export async function confirmedOperation<T>(
  message: string,
  send: () => Promise<T>,
  refused?: (error: unknown) => boolean,
): Promise<T> {
  try {
    return await send();
  } catch (error) {
    // The control plane explicitly refused this write during recovery.
    if (error instanceof UnsentOperation || isUnverifiedContext(error) || refused?.(error))
      throw error;
    if (
      isApiError(error) &&
      error.payload &&
      error.status &&
      error.status >= 400 &&
      error.status < 500
    )
      throw error;
    throw new MissingOperationReceipt(message, error);
  }
}

// The browser may have lost the receipt after a successful import. This
// is not evidence that the gateway itself lost its database transaction.
export class MissingRestoreReceipt extends Error {
  constructor(cause: unknown) {
    super('No restore receipt', { cause });
    this.name = 'MissingRestoreReceipt';
  }
}

export function isUnverifiedContext(error: unknown) {
  return (
    isApiError(error) &&
    error.status === 503 &&
    (error.payload?.error === 'context_restore_unverified' ||
      error.payload?.error === 'context_change_unverified')
  );
}

export function toApiError(error: unknown): ApiError {
  if (error instanceof ApiError) {
    return error;
  }
  if (error instanceof Error) {
    return new ApiError(error.message, { cause: error });
  }
  return new ApiError('Unknown API error', { cause: error });
}

export function isSelectorNotRegisteredError(error: unknown): error is ApiError {
  return isApiError(error) && error.status === 404;
}

export function isRegistryUnavailableError(error: unknown): error is ApiError {
  return (
    isApiError(error) && error.status === 500 && error.message.toLowerCase().includes('registry')
  );
}

export interface UsageConflictDetails {
  selector?: string;
  hash?: string;
  count?: number;
  instances?: string[];
}

export function extractUsageConflictDetails(error: unknown): UsageConflictDetails | null {
  if (!isApiError(error)) {
    return null;
  }
  if (error.status !== 409 || error.payload?.error !== 'strategy_revision_in_use') return null;
  const details = error.payload.details;
  const usage = details?.usage;
  if (!usage || typeof usage !== 'object') return null;
  const { count, instances, hash } = usage as Record<string, unknown>;
  if (!Array.isArray(instances) || !instances.every((name) => typeof name === 'string'))
    return null;
  return {
    selector: typeof details?.selector === 'string' ? details.selector : undefined,
    hash: typeof hash === 'string' ? hash : undefined,
    count: typeof count === 'number' ? count : instances.length,
    instances,
  };
}
