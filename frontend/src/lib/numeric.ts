// Compare decimal spellings without constructing 10 ** exponent. Inputs
// are numeric literals, or empty for an unset decimal-text limit.
export function decimalKey(text: string) {
  if (!text) return '';
  const [value, exponent = '0'] = text.replace(/^[+-]/, '').split(/[eE]/);
  const [whole, fraction = ''] = value.split('.');
  const significant = (whole + fraction).replace(/^0+/, '');
  if (!significant) return '0';
  let end = significant.length;
  while (end > 0 && significant[end - 1] === '0') end--;
  const power = Number(exponent) - fraction.length + significant.length - end;
  if (!Number.isSafeInteger(power)) throw new Error('Unsupported decimal exponent');
  return (text.startsWith('-') ? '-' : '') + significant.slice(0, end) + 'e' + power;
}

// JSON.stringify uses the shortest round-tripping decimal, which may
// differ from the operator's literal even when Number.isFinite succeeds.
export function fitsWireNumber(text: string) {
  const n = Number(text);
  if (!Number.isFinite(n) || (Number.isInteger(n) && !Number.isSafeInteger(n))) return false;
  if (n === 0) return !/[1-9]/.test(text.split(/[eE]/)[0]);
  return decimalKey(text) === decimalKey(String(n));
}

export const lostPrecision = 'This number would lose precision. Check the digits and exponent.';
