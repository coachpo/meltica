import { fitsWireNumber, lostPrecision } from './numeric';
import { validDuration } from './duration';
import type { SettingsSchema } from './types';
import { isSensitiveSettingKey, redactSettings } from './settings';
import { readDocument } from './document';

export type Values = Record<string, string>;
export function isBoolean(field: SettingsSchema) {
  return /^(bool|boolean)$/i.test(field.type);
}

export function asInput(value: unknown) {
  if (value === undefined || value === null) return '';
  return typeof value === 'string' ? value : JSON.stringify(value);
}

export function initialValues(schema: SettingsSchema[], source?: Record<string, unknown>): Values {
  return Object.fromEntries(
    schema.map((field) => {
      const raw = isSensitiveSettingKey(field.name)
        ? ''
        : asInput(source && Object.hasOwn(source, field.name) ? source[field.name] : field.default);
      // The form must select exactly the boolean that coerce will submit.
      return [field.name, isBoolean(field) ? raw.trim() : raw];
    }),
  );
}

function coerce(field: SettingsSchema, raw: string) {
  const clean = raw.trim();
  switch (field.type.toLowerCase()) {
    case 'int':
    case 'integer':
      if (!/^[+-]?\d+$/.test(clean) || !Number.isSafeInteger(Number(clean)))
        throw new Error('Enter a whole number.');
      return Number(clean);
    case 'decimal':
    case 'number':
    case 'double':
    case 'float':
      if (
        !/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/.test(clean) ||
        !Number.isFinite(Number(clean))
      )
        throw new Error('Enter a decimal number.');
      if (field.type.toLowerCase() === 'decimal') return clean;
      if (!fitsWireNumber(clean)) throw new Error(lostPrecision);
      return Number(clean);
    case 'bool':
    case 'boolean':
      if (clean !== 'true' && clean !== 'false') throw new Error('Choose true or false.');
      return clean === 'true';
    case 'duration':
      if (!validDuration(clean)) throw new Error('Enter a duration with units, such as 5s or 15m.');
      return clean;
    case 'object':
    case 'json':
    case 'array':
      return readDocument(clean);
    default:
      return typeof field.default === 'object' && field.default !== null
        ? readDocument(clean)
        : raw;
  }
}

// Preserve opaque settings when editing the same schema; never put a
// credential value returned by a read into an input or a subsequent write.
export function readValues(
  schema: SettingsSchema[],
  values: Values,
  original?: Record<string, unknown>,
  keepSecrets = false,
) {
  const fields: Values = {};
  const config = redactSettings(original ?? {});
  for (const field of schema) {
    const raw = values[field.name] ?? '';
    if (!raw.trim()) {
      delete config[field.name];
      if (field.required && !(keepSecrets && isSensitiveSettingKey(field.name)))
        fields[field.name] = 'This value is required.';
      continue;
    }
    try {
      const value = coerce(field, raw);
      Object.defineProperty(config, field.name, {
        value,
        writable: true,
        configurable: true,
        enumerable: true,
      });
    } catch (error) {
      fields[field.name] = error instanceof Error ? error.message : 'Check this value.';
    }
  }
  return { config, fields };
}
