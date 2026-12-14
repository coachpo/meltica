import { contextBackupSchema } from './api/schemas';
import type { ContextBackupPayload } from './types';

export { getSensitiveKeyFragments } from './settings';

export function sanitizeContextBackupPayload(input: unknown): ContextBackupPayload {
  return contextBackupSchema.parse(input);
}

export function formatContextBackupPayload(payload: ContextBackupPayload): string {
  return JSON.stringify(sanitizeContextBackupPayload(payload), null, 2);
}
