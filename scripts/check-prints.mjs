// A verified scan of a time window alone is not evidence that every
// print arrived. Check the original ID chain across page boundaries.
import assert from 'node:assert/strict';
import { sequence } from './archive-evidence.mjs';
import { readHistory, checkSavedBacktest } from './backtest-evidence.mjs';
import { units } from './sample-ledger.mjs';

function readPrints(request, window) {
  const binance = window.key.startsWith('binance:');
  assert.equal(window.feed, binance ? 'aggTrades' : 'trades');
  let previous;
  return readHistory(request, window, (point) => {
    const id = sequence(point.sequence);
    if (previous !== undefined) assert.equal(id, previous + 1n, 'Missing trade sequence');
    previous = id;
    assert.ok(units(point.quantity) > 0n && ['buy', 'sell'].includes(point.side));
    if (binance) {
      assert.ok(['binance:aggTrades', 'binance:aggTrade'].includes(point.origin));
      assert.ok(sequence(point.firstId) <= sequence(point.lastId), 'Reversed trade ID range');
    } else {
      assert.match(point.origin, /^okx:(?:history-trades|trades-all):/);
      assert.ok(id > 0n);
    }
  });
}

export function checkPrints(request, id) {
  return checkSavedBacktest(request, id, readPrints);
}
