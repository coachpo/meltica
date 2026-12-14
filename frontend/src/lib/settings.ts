const sensitiveKeys = [
  'secret',
  'passphrase',
  'api_key',
  'private_key',
  'privkey',
  'token',
  'password',
  'access_key',
] as const;

const normalize = (key: string) => key.toLowerCase().replace(/[-_\s]/g, '');
const fragments = sensitiveKeys.map(normalize);

export function isSensitiveSettingKey(key: string) {
  const name = normalize(key);
  return fragments.some((part) => name.includes(part));
}

export function getSensitiveKeyFragments(): readonly string[] {
  return sensitiveKeys;
}

function redact(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(redact);
  if (!value || typeof value !== 'object') return value;
  return redactSettings(Object.fromEntries(Object.entries(value)));
}

// Redact only settings, not identifiers or provider names in scope maps.
export function redactSettings(settings: Record<string, unknown>): Record<string, unknown> {
  return Object.fromEntries(
    Object.entries(settings)
      .filter(([name]) => !isSensitiveSettingKey(name))
      .map(([name, value]) => [name, redact(value)]),
  );
}

// The gateway writes maps in key order. Preserve array ordering, types,
// empty strings and exact decimal strings when checking its receipt.
export function sameSettings(a: Record<string, unknown>, b: Record<string, unknown>) {
  const key = (data: Record<string, unknown>) =>
    JSON.stringify(data, (_, value) =>
      value && typeof value === 'object' && !Array.isArray(value)
        ? Object.fromEntries(
            Object.keys(value)
              .sort()
              .map((k) => [k, value[k]]),
          )
        : value,
    );
  return key(a) === key(b);
}
