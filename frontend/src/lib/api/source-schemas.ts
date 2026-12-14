import { checkedRecord } from '@/lib/checked-record';
import { z } from 'zod';
import { canonicalHash, isStrategyPart, moduleKey, validAlias } from '@/lib/strategy-selector';
import type {
  SourceReview,
  SourceSnapshot,
  StrategyOrigin,
  StrategySource,
  StrategySources,
} from '@/lib/types';

const text = z.string().min(1);
const commit = z.string().regex(/^(?:[a-f0-9]{40}|[a-f0-9]{64})$/);
const hash = z.string().regex(/^sha256:[a-f0-9]{64}$/);
const contract = z.int().positive().max(2147483647);
const contracts = z
  .array(contract)
  .min(1)
  .refine((values) => new Set(values).size === values.length);
const name = text.refine(
  (value) => isStrategyPart(value) && moduleKey(value) === value && !canonicalHash(value),
);
const identity = { kind: z.literal('git'), id: z.uuid(), name: text, ref: text, commit };

// Keep credentials out of form submissions and never display an address
// in a response that has switched to a credential-bearing URL.
export function validRepository(value: string) {
  if (!value || value.trim() !== value || /[?#\\\p{Cc}]/u.test(value)) return false;
  if (!value.includes('://'))
    return /^(?!-)[^\s@:/]+@(?!-)(?:\[[^\s\]]+\]|[^\s@:/]+):.+$/u.test(value);
  const scheme = value.slice(0, value.indexOf('://')).toLowerCase();
  if (scheme === 'file') return /^file:\/\/\//i.test(value) && !/%00/i.test(value);
  if (scheme !== 'https' && scheme !== 'ssh') return false;
  const authority = value.slice(value.indexOf('://') + 3).split('/')[0];
  if (!authority || (scheme === 'https' && authority.includes('@'))) return false;
  if (
    authority.includes('@') &&
    (!/^[^@\s:]+@[^@]+$/.test(authority) || /%(?:3a|40|2f|5c)/i.test(authority.split('@')[0]))
  )
    return false;
  try {
    const url = new URL(value);
    return (
      !!url.hostname &&
      !authority.endsWith(':') &&
      (!url.port || Number(url.port) > 0) &&
      !url.hostname.startsWith('-') &&
      !url.password &&
      !url.username.startsWith('-')
    );
  } catch {
    return false;
  }
}
const address = text.refine(validRepository);
export const gitOriginSchema = z.object({ ...identity, repositoryUrl: address.optional() });
export const originSchema = z.discriminatedUnion('kind', [
  z.strictObject({ kind: z.literal('local') }),
  gitOriginSchema,
]) satisfies z.ZodType<StrategyOrigin>;
export const installed = { origin: originSchema, contract };
export const strategySourceSchema = z
  .object({
    ...identity,
    name: text.optional(),
    repositoryUrl: address,
    commit: commit.optional(),
    syncedAt: z.int().positive().optional(),
    syncRevision: z.int().nonnegative(),
    syncError: text.optional(),
  })
  .refine(
    (s) =>
      !!s.commit === !!s.name &&
      !!s.commit === !!s.syncedAt &&
      (s.syncRevision === 0 ? !s.commit && !s.syncError : !!s.commit || !!s.syncError),
  ) satisfies z.ZodType<StrategySource>;
export const strategySourcesSchema = z
  .object({
    sources: z.array(strategySourceSchema),
    contracts,
  })
  .refine(
    ({ sources }) => new Set(sources.map((s) => s.id)).size === sources.length,
  ) satisfies z.ZodType<StrategySources>;
export const sourceSubscriptionSchema = z.strictObject({
  repositoryUrl: address,
  ref: z.string().optional(),
});
export const selectionSchema = z.strictObject({ name, hash });
const offer = z
  .object({
    name,
    hash,
    tag: text,
    contract,
    aliases: z.array(text),
    compatible: z.boolean(),
    registered: z.boolean(),
    registeredContract: contract.optional(),
    requiresClaim: z.boolean(),
    aliasTargets: checkedRecord(text, hash),
    latestHash: hash.optional(),
    conflict: gitOriginSchema.optional(),
  })
  .refine(
    (r) =>
      validAlias(r.name, r.tag) &&
      r.aliases.every((tag) => validAlias(r.name, tag)) &&
      Object.keys(r.aliasTargets).every((k) => r.aliases.includes(k)) &&
      (!r.aliases.includes('latest') || r.aliasTargets.latest === r.latestHash),
  );
export const snapshotSchema = z
  .object({
    source: strategySourceSchema,
    contracts,
    registryRevision: hash,
    revisions: z.array(offer),
  })
  .refine(({ source, contracts, revisions }) => {
    if (!source.commit && revisions.length) return false;
    const keys = new Set<string>(),
      aliases = new Map<string, Set<string>>();
    for (const row of revisions) {
      const compatible =
        contracts.includes(row.contract) &&
        (!row.registered || row.registeredContract === row.contract);
      if (
        keys.has(row.hash) ||
        row.registered !== (row.registeredContract !== undefined) ||
        row.compatible !== compatible
      )
        return false;
      keys.add(row.hash);
      const tags = aliases.get(row.name) ?? new Set<string>();
      for (const tag of row.aliases) {
        if (tags.has(tag)) return false;
        tags.add(tag);
      }
      aliases.set(row.name, tags);
    }
    return [...aliases.values()].every((s) => s.has('latest'));
  }) satisfies z.ZodType<SourceSnapshot>;
export const registrationSchema = z.strictObject({
  commit,
  syncRevision: z.int().positive(),
  registryRevision: hash,
  revisions: z.array(selectionSchema).min(1),
  moveLatest: z.array(name).optional(),
});
export const aliasSchema = z
  .object({ name, hash, tag: text, previous: hash.optional() })
  .refine((row) => validAlias(row.name, row.tag));
export const impactSchema = z.object({
  id: text,
  originId: z.uuid(),
  selector: text,
  hash,
  running: z.boolean(),
  dryRun: z.boolean(),
  nextHash: hash,
});
export const sourceReviewSchema = z.object({
  key: hash,
  controlRevision: text,
  source: strategySourceSchema,
  registryRevision: hash,
  nextRegistryRevision: hash,
  revisions: z.array(z.object({ ...installed, name, hash, tag: text, added: z.boolean() })).min(1),
  claims: z.array(name),
  aliases: z.array(aliasSchema),
  kept: z.array(aliasSchema),
  affected: z.array(impactSchema),
}) satisfies z.ZodType<SourceReview>;
