import type { SourceSelection } from './types';

export function revisionSelector({ name, hash }: SourceSelection) {
  return name + '@' + hash;
}

// The registry lowercases a module name one code point at a time.
// Whole-string case mapping would introduce a final sigma in Greek or
// turn a dotted capital I into a two-code-point identifier.
export function moduleKey(value: string) {
  return Array.from(value, (c) => (c === '\u0130' ? 'i' : c.toLowerCase())).join('');
}

// An alias and a bare SHA-256 pin share the colon separator. A tag must
// be usable in a selector without resolving to another module's hash.
export function validAlias(name: string, tag: string) {
  return isStrategyPart(name) && isStrategyPart(tag) && !canonicalHash(name + ':' + tag);
}

export function isStrategyPart(value: string) {
  return (
    !!value &&
    value !== '__proto__' &&
    value !== '.' &&
    value.trim() === value &&
    !value.startsWith('\u0085') &&
    !value.endsWith('\u0085') &&
    !/[\uD800-\uDFFF]/u.test(value) &&
    !value.includes('..') &&
    !/[\\/:@\0]/.test(value)
  );
}

export function canonicalHash(value: string) {
  return /^(?:sha256:)?[\da-f]{64}$/i.test(value)
    ? 'sha256:' + value.toLowerCase().replace(/^sha256:/, '')
    : undefined;
}
