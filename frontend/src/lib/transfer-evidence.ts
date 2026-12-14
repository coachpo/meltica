import type { TransferProfile, TransferIntent, TransferRecord, TransferReview } from './types';

export type TransferTerms = Omit<TransferReview, 'proof'>;
export interface TransferAttempt {
  id: string;
  terms?: TransferTerms;
  result?: TransferRecord;
  // A lost local save may leave an exchange ID only in this tab.
  receipt?: TransferRecord;
  pending?: boolean;
  failure?: boolean;
  reason?: string;
  conflict?: boolean;
}

export const outstanding = (row: TransferRecord) =>
  row.state === 'pending' || row.state === 'unknown';

export function matchesTransferState(
  row: TransferRecord,
  state?: TransferRecord['state'] | 'unresolved',
) {
  return !state || (state === 'unresolved' ? outstanding(row) : row.state === state);
}

type Account = Pick<TransferProfile, 'provider' | 'account' | 'venue' | 'mode' | 'dependents'>;
export function sameAccount(a: Account, b: Account) {
  return (
    a.provider === b.provider &&
    a.account === b.account &&
    a.venue === b.venue &&
    a.mode === b.mode &&
    a.dependents.length === b.dependents.length &&
    a.dependents.every((d, i) => {
      const other = b.dependents[i];
      return (
        d.id === other.id &&
        d.originId === other.originId &&
        d.provider === other.provider &&
        d.running === other.running &&
        d.dryRun === other.dryRun
      );
    })
  );
}
export function sameInstruction(a: TransferIntent, b: TransferIntent) {
  return (
    a.provider === b.provider &&
    a.asset === b.asset &&
    a.amount === b.amount &&
    a.from === b.from &&
    a.to === b.to
  );
}
export function sameTransferTerms(a: TransferTerms, b: TransferTerms) {
  return (
    a.id === b.id &&
    sameInstruction(a, b) &&
    sameAccount(a, b) &&
    a.checked === b.checked &&
    a.expires === b.expires &&
    a.available === b.available &&
    a.basis === b.basis
  );
}

// The database allows only forward transitions of an unresolved record.
// Update times can tie. The revision is a decimal int64 encoded as text.
export function continuesRecord(before: TransferRecord, after: TransferRecord) {
  if (
    !sameTransferTerms(before, after) ||
    before.requested !== after.requested ||
    (before.venueId && before.venueId !== after.venueId)
  )
    return false;
  if (before.journalVersion === after.journalVersion)
    return (
      before.updated === after.updated &&
      before.state === after.state &&
      before.code === after.code &&
      before.venueId === after.venueId
    );
  return (
    BigInt(before.journalVersion) < BigInt(after.journalVersion) &&
    outstanding(before) &&
    !(before.state === 'pending' && after.state === 'unknown')
  );
}

export function mergeTransfer(attempt: TransferAttempt, next?: TransferRecord): TransferAttempt {
  if (!next || attempt.conflict) return attempt;
  const { result, receipt } = attempt;
  const terms = attempt.terms ?? result ?? receipt;
  const prior = result ?? receipt;
  const provisional = next.code === 'result_not_persisted';
  const venue = receipt?.venueId ?? result?.venueId;
  if (
    attempt.id !== next.id ||
    (terms && !sameTransferTerms(terms, next)) ||
    (prior && prior.requested !== next.requested) ||
    (venue && next.venueId && venue !== next.venueId) ||
    (receipt?.venueId && !outstanding(next) && !next.venueId) ||
    (provisional && next.venueId && result && !outstanding(result) && !result.venueId)
  )
    return { ...attempt, conflict: true };
  // A provisional receipt is additional evidence, not a journal transition.
  if (provisional) return { ...attempt, receipt: receipt?.venueId ? receipt : next };
  if (!result) return { ...attempt, result: next };
  const older = BigInt(next.journalVersion) < BigInt(result.journalVersion);
  if (!(older ? continuesRecord(next, result) : continuesRecord(result, next)))
    return { ...attempt, conflict: true };
  if (older || next.journalVersion === result.journalVersion) return attempt;
  return { ...attempt, result: next };
}
