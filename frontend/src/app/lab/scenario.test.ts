import { expect, it } from 'vitest';
import type { MarketInstrument } from '@/lib/types';
import { parseScenario } from './scenario';

const contract: MarketInstrument = {
  key: 'okx:SWAP:X-Y',
  venue: 'okx',
  segment: 'SWAP',
  nativeId: 'X-Y',
  category: 'perpetual',
  listed: true,
  state: 'live',
  observedAt: 100,
  model: 'future',
  feeds: ['trades', '1m', 'mark1m', 'funding'],
};

it('uses the full input scale for fee, spread, participation and maintenance boundaries', () => {
  const tiny = '0.' + '0'.repeat(35) + '1';
  const edits = {
    makerBps: '9999.' + '9'.repeat(36),
    participationPct: '100.' + '0'.repeat(35) + '1',
    leverage: '2',
    maintenanceBps: '4999.' + '9'.repeat(36),
    halfSpreadBps: '9999.' + '9'.repeat(36),
    slippageBps: '0',
  };
  const onlyPct = parseScenario(contract, edits);
  expect(Object.keys(onlyPct.errors)).toEqual(['participationPct']);
  expect(parseScenario(contract, { ...edits, slippageBps: tiny }).errors.slippageBps).toBeTruthy();
  const safe = parseScenario(contract, { ...edits, participationPct: '100' });
  expect(safe.errors).toEqual({});
  expect(safe.parameters).toMatchObject({
    halfSpreadBps: edits.halfSpreadBps,
    makerBps: edits.makerBps,
    maintenanceBps: edits.maintenanceBps,
  });
  expect(
    parseScenario(contract, { leverage: '2', maintenanceBps: '5000' }).errors.maintenanceBps,
  ).toBeTruthy();
});
