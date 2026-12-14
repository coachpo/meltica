import { expect, it } from 'vitest';
import { durationNanos, validDuration } from './duration';
import { readValues } from './configuration';
it('validates compound units before accepting a duration', () => {
  const schema = [{ name: 'cooldown', type: 'duration', required: true }];
  for (const input of ['1m30s', '1.5h2.5s10ms', '100µs', '0s', '.25s', '9223372036854775807ns']) {
    expect(readValues(schema, { cooldown: input }).config.cooldown).toBe(input);
  }
  for (const input of ['1m30', '1minute', '-1s', '1 s', '9223372036854775808ns', '1s?', '']) {
    expect(readValues(schema, { cooldown: input }).fields.cooldown).toBeTruthy();
  }
  expect(validDuration('0.4ns0.6ns', true)).toBe(false);
  expect(validDuration('1ns', true)).toBe(true);
});

it('compares risk receipts at the gateway nanosecond boundary', () => {
  expect(durationNanos('90s')).toBe(durationNanos('1m30s'));
  expect(durationNanos('17s123ms1.012μs')).toBe(BigInt('17123001012'));
  expect(durationNanos('.99999999999999999s')).toBe(BigInt(1000000000));
  expect(durationNanos('0.9999999999999999999999m')).toBe(BigInt('59999999999'));
  expect(durationNanos('2562047h47m16.854775807s')).toBe(BigInt('9223372036854775807'));
  expect(durationNanos('2562047h47m16.854775808s')).toBeUndefined();
});
