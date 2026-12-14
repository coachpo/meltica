import { z } from 'zod';

// z.record omits an own __proto__ key. Losing it from a scope or a
// registry can turn an apparently faithful copy into a destructive edit.
export function checkedRecord<T extends z.ZodType>(key: z.ZodString, value: T) {
  return z.preprocess(
    (input, ctx) => {
      if (input !== null && typeof input === 'object' && Object.hasOwn(input, '__proto__')) {
        ctx.addIssue({ code: 'custom', message: 'The JSON key __proto__ is reserved.' });
        return z.NEVER;
      }
      return input;
    },
    z.record(key, value),
  );
}
