import { describe, expect, it } from 'vitest';
import {
  pendingTransfer,
  transferProfile as profile,
  transferInput as input,
} from '@/mocks/transfers';
import { eligible, instruction, unchanged } from './terms';

describe('reviewing an internal transfer', () => {
  it('permits only positive decimal amounts, supported wallet pairs and exact asset codes', () => {
    expect(instruction(profile, { ...input, asset: ' usdt ' })).toEqual({
      intent: input,
      errors: {},
    });
    for (const amount of [
      '0.000',
      '1.',
      '-1',
      '1e-8',
      '1,000',
      '1'.repeat(41),
      '1.' + '0'.repeat(37),
    ])
      expect(instruction(profile, { ...input, amount }).errors.amount).toBeDefined();
    for (const asset of ['BTC-USDT:USD', 'BTC/USDT', '€', 'ß', 'ETH ' + ' '.repeat(2) + '!'])
      expect(instruction(profile, { ...input, asset }).errors.asset).toBeDefined();
    for (const to of ['funding', 'external', 'um'])
      expect(instruction(profile, { ...input, to }).errors.to).toBeDefined();
    expect(eligible({ ...profile, transferPermission: 'denied' })).toBe(false);
    expect(eligible({ ...profile, transferPermission: 'unknown' })).toBe(false);
    expect(eligible({ ...profile, routes: [] })).toBe(false);
  });
  it('invalidates an inspection after replacement even if the display ID and credentials are reused', () => {
    const review = { ...pendingTransfer, proof: 'a'.repeat(64) };
    expect(unchanged(profile, review)).toBe(true);
    expect(unchanged(profile, { ...review, account: 'another' })).toBe(false);
    expect(unchanged(profile, { ...review, mode: 'portfolio' })).toBe(false);
    expect(
      unchanged(profile, {
        ...review,
        dependents: [
          { ...profile.dependents[0], originId: '37b73f53-5fc2-464a-849f-69afc8c20b41' },
        ],
      }),
    ).toBe(false);
  });
});
