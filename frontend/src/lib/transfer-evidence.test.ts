import { it, expect } from 'vitest';
import { pendingTransfer } from '@/mocks/transfers';
import { mergeTransfer, type TransferAttempt } from './transfer-evidence';

const pending = { ...pendingTransfer, journalVersion: '9007199254740992' };
const completed = { ...pending, state: 'succeeded' as const, journalVersion: '9007199254740993' };
const last = { id: pending.id, result: completed };
it('orders exact versions, not response times or floating point approximations', () => {
  const entry: TransferAttempt = { id: pending.id, result: pending };
  expect(mergeTransfer(entry, completed).result).toEqual(completed);
  expect(mergeTransfer(last, pending).result).toEqual(completed);
  expect(mergeTransfer(last, { ...pending, updated: pending.updated + 5000 }).result).toEqual(
    completed,
  );
  expect(mergeTransfer(last, completed).conflict).toBeFalsy();
  for (const patch of [
    { ...completed, state: 'failed' as const },
    { ...completed, venueId: 'different' },
    { ...completed, mode: 'different' },
    { ...completed, requested: completed.requested + 1 },
    { ...pending, journalVersion: '9007199254740994' },
  ]) {
    expect(mergeTransfer(last, patch).conflict).toBe(true);
  }
});
it('keeps unsaved exchange evidence distinct and never substitutes an ID or amended review', () => {
  const original = {
    ...pending,
    state: 'unknown' as const,
    code: 'dispatch_unconfirmed',
    venueId: undefined,
  };
  const provisional = { ...original, code: 'result_not_persisted', venueId: pending.venueId };
  const current = mergeTransfer({ id: original.id, result: original }, provisional);
  expect(current.result).toEqual(original);
  expect(current.receipt).toEqual(provisional);
  expect(mergeTransfer(current, { ...completed, venueId: 'unrelated' }).conflict).toBe(true);
  expect(mergeTransfer(current, completed).result).toEqual(completed);
  expect(mergeTransfer(last, { ...provisional, account: 'foreign' }).conflict).toBe(true);
  expect(
    mergeTransfer({ id: pending.id, terms: pending }, { ...pending, asset: 'ETH' }).conflict,
  ).toBe(true);
});
