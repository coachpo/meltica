import { normalizedSelector, reviewedStrategyName } from '@/lib/instance-definition';
import { canonicalHash } from '@/lib/strategy-selector';
import { checkedRecord } from '@/lib/checked-record';
import { z } from 'zod';
import { instanceSpecSchema } from '@/lib/api/schemas';
import { readDocument, documentError } from '@/lib/document';
import { redactSettings } from '@/lib/settings';
import type { Presentation } from '@/lib/locale';
import type { InstanceSnapshotResponse, InstanceSpec } from '@/lib/types';

const draftSchema = z.strictObject({
  id: z.string(),
  strategy: z.strictObject({
    contract: z.int().positive().max(2147483647).optional(),
    identifier: z.string(),
    selector: z.string().optional(),
    hash: z.string().optional(),
    tag: z.string().optional(),
    config: checkedRecord(z.string(), z.unknown()).refine(
      (value) => value.dry_run === undefined || typeof value.dry_run === 'boolean',
      'dry_run must be true or false.',
    ),
  }),
  scope: checkedRecord(z.string(), z.strictObject({ symbols: z.array(z.string()) })),
});

export function emptySpec(raw = ''): InstanceSpec {
  const selector = normalizedSelector(raw);
  return {
    id: '',
    strategy: { identifier: selector.split(/[:@]/)[0], selector, config: { dry_run: true } },
    scope: {},
  };
}

export function onlySpec({ id, strategy, scope }: InstanceSpec): InstanceSpec {
  return { id, strategy: { ...strategy, config: redactSettings(strategy.config) }, scope };
}

export function formatInstanceSpec(spec: InstanceSpec) {
  return JSON.stringify(onlySpec(spec), null, 2);
}

export function parseInstanceSpecDraft(
  raw: string,
  strict = true,
  ui?: Presentation,
): { spec?: InstanceSpec; error?: string } {
  try {
    const source = readDocument(raw);
    const parsed = strict ? instanceSpecSchema.parse(source) : draftSchema.parse(source);
    if (
      JSON.stringify(parsed.strategy.config) !==
      JSON.stringify(redactSettings(parsed.strategy.config))
    ) {
      return {
        error:
          'Remove credential fields from strategy settings. Use the provider for account access.',
      };
    }
    const spec = onlySpec(parsed);
    const strategy = spec.strategy;
    strategy.identifier = normalizedSelector(strategy.identifier.trim());
    if (strategy.selector != null) strategy.selector = normalizedSelector(strategy.selector.trim());
    if (strategy.tag != null) strategy.tag = strategy.tag.trim();
    if (strategy.hash != null)
      strategy.hash = canonicalHash(strategy.hash.trim()) ?? strategy.hash.trim();
    if (strict && !reviewedStrategyName(spec.strategy)) {
      return { error: 'Use the same strategy name and revision in identifier and selector.' };
    }
    spec.strategy.config.dry_run ??= true;
    return { spec };
  } catch (error) {
    return { error: documentError(error, ui) };
  }
}

export function immutableError(base: InstanceSpec, spec: InstanceSpec) {
  if (base.id !== spec.id) return 'The instance ID cannot change.';
}

export function instanceVersion(row: InstanceSnapshotResponse) {
  return JSON.stringify([
    row.originId,
    row.running,
    row.pendingStop,
    row.baseline,
    formatInstanceSpec(row),
  ]);
}

export type SavedDraft = { mode: 'guided' | 'json'; baseVersion?: string; spec: InstanceSpec };

export function draftKey(editId?: string, preset?: string) {
  return 'meltica.instance-draft:' + JSON.stringify([editId || null, preset || null]);
}

export function draftSnapshot(key: string) {
  try {
    return window.sessionStorage.getItem(key);
  } catch {
    return null;
  }
}

export function persistedDraft(raw: string | null): SavedDraft | undefined {
  if (!raw) return;
  try {
    const result = z
      .object({
        mode: z.enum(['guided', 'json']),
        baseVersion: z.string().optional(),
        spec: draftSchema,
      })
      .parse(JSON.parse(raw));
    return { ...result, spec: onlySpec(result.spec) };
  } catch {
    return;
  }
}

export function persistDraft(key: string, draft?: SavedDraft) {
  try {
    if (draft)
      window.sessionStorage.setItem(key, JSON.stringify({ ...draft, spec: onlySpec(draft.spec) }));
    else window.sessionStorage.removeItem(key);
  } catch {
    // Storage is optional; the form remains editable without it.
  }
}
