// Minute history is indexed at the open and delivered only at the close.
import assert from 'node:assert/strict';
import { readHistory, checkSavedBacktest } from './backtest-evidence.mjs';

const minute = 60_000;

export async function readBars(request, window) {
  const { key, feed, from, to } = window;
  assert.equal(feed, '1m');
  assert.ok(from % minute === 0 && to % minute === 0);
  const evidence = await readHistory(request, window, (point, index) => {
    assert.equal(point.time, from + index * minute, 'Missing or displaced minute');
    assert.equal(point.sequence, String(point.time));
    assert.equal(
      point.origin,
      key.startsWith('binance:') ? 'binance:klines' : 'okx:history-candles',
    );
  });
  assert.equal(evidence.rows.length, (to - from) / minute);
  return evidence;
}

export function checkBars(request, id) {
  return checkSavedBacktest(request, id, readBars);
}
