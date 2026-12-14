// Helpers for exact, independently computed acceptance ledgers.
import assert from 'node:assert/strict';

export const scale = 10n ** 24n;
export function units(text) {
  assert.equal(typeof text, 'string');
  assert.match(text, /^-?\d+(?:\.\d{1,24})?$/);
  const [whole, fraction = ''] = text.split('.');
  return BigInt(whole + fraction.padEnd(24, '0'));
}

export function exact(numerator, denominator) {
  assert.equal(numerator % denominator, 0n, 'Sample needs more than 24 decimal places');
  return numerator / denominator;
}

// Use a single agreed rounding rule only where the model divides or
// outputs a 24-place amount. Never add previously rounded display fields.
export function nearest(numerator, denominator) {
  assert(denominator > 0n);
  const sign = numerator < 0n ? -1n : 1n;
  return sign * ((sign * numerator + denominator / 2n) / denominator);
}

export async function reference(request, key, feed, from, to) {
  const page = await request(
    '/markets/events?' + new URLSearchParams({ key, feed, from, to, limit: 2 }),
  );
  assert.equal(page.key, key);
  assert.equal(page.feed, feed);
  assert.deepEqual(page.gaps, []);
  assert.equal(page.items.length, 1);
  assert.equal(page.next, undefined);
  assert.equal(page.items[0].time, from);
  return page.items[0];
}
