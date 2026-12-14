import {
  MissingRestoreReceipt,
  UnsentOperation,
  isApiError,
  isUnverifiedContext,
  transferReviewProblem,
} from './errors';
import { controlHeaders, connectionUnavailableSchema } from './control';
import type { ContextBackupPayload, RestoreContextResponse } from '@/lib/types';
import {
  contextBackupSchema,
  restoreContextResponseSchema,
  restoreRejectedSchema,
} from './schemas';
import { requestJson } from './http';

export async function fetchContextBackup(signal?: AbortSignal): Promise<ContextBackupPayload> {
  return requestJson({
    path: '/context/backup',
    signal,
    expectedStatus: 200,
    controlDocument: true,
    schema: contextBackupSchema,
  });
}

export async function restoreContextBackup(
  payload: ContextBackupPayload,
  revision: string,
  transferReview?: string,
  beforeSend?: () => void,
): Promise<RestoreContextResponse> {
  const headers = controlHeaders(revision, transferReview);
  const body = contextBackupSchema.parse(payload);
  try {
    return await requestJson({
      beforeSend,
      headers,
      path: '/context/backup',
      method: 'POST',
      expectedStatus: 200,
      controlDocument: true,
      errorSchemas: { 500: restoreRejectedSchema, 503: connectionUnavailableSchema },
      body,
      schema: restoreContextResponseSchema,
    });
  } catch (error) {
    if (
      error instanceof UnsentOperation ||
      isUnverifiedContext(error) ||
      transferReviewProblem(error)
    )
      throw error;
    if (
      isApiError(error) &&
      error.payload &&
      error.status &&
      error.status >= 400 &&
      error.status <= 500
    )
      throw error;
    throw new MissingRestoreReceipt(error);
  }
}
