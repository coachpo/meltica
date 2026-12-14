const ns: Record<string, number> = {
  ns: 1,
  us: 1000,
  µs: 1000,
  μs: 1000,
  ms: 1e6,
  s: 1e9,
  m: 60e9,
  h: 3600e9,
};
const maxDuration = BigInt('9223372036854775807');

// Go duration literals truncate each positive fraction to nanoseconds.
// Validate the whole string, not a prefix such as the first part of 1m30s.
export function durationNanos(text: string): bigint | undefined {
  const input = text.trim().replace(/^\+/, '');
  if (input === '0') return BigInt(0);
  if (!input) return undefined;
  let total = BigInt(0);
  const part = /(\d+(?:\.\d*)?|\.\d+)(ns|us|µs|μs|ms|s|m|h)/y;
  while (part.lastIndex < input.length) {
    const match = part.exec(input);
    if (!match) return undefined;
    const [whole, fraction = ''] = match[1].split('.');
    const significant = whole.replace(/^0+/, '');
    if (significant.length > 19) return undefined;
    const unit = BigInt(ns[match[2]]);
    total += BigInt(significant || '0') * unit;
    if (fraction) {
      // Go's ParseDuration accumulates the whole units exactly, but uses
      // a scaled fraction before truncation. For a long fraction that can
      // differ by one nanosecond from truncating the literal itself.
      let value = BigInt(0),
        scale = 1;
      for (const digit of fraction) {
        const next = value * BigInt(10) + BigInt(digit);
        if (next > maxDuration + BigInt(1)) break;
        value = next;
        scale *= 10;
        if (!Number.isFinite(scale)) break;
      }
      total += BigInt(Math.trunc(Number(value) * (Number(unit) / scale)));
    }
    if (total > maxDuration) return undefined;
  }
  return total;
}

export function validDuration(text: string, positive = false) {
  const ns = durationNanos(text);
  return ns !== undefined && (!positive || ns > BigInt(0));
}
