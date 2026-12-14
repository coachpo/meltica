import type { ContextBackupPayload, InstanceSummary, Provider } from '@/lib/types';
import { readDocument } from '@/lib/document';
import { sanitizeContextBackupPayload } from '@/lib/context-backup';
import { bytes, requestLimit } from '@/lib/display';

export function parseBackup(text: string) {
  const clean = sanitizeContextBackupPayload(readDocument(text));
  if (bytes(JSON.stringify(clean)) > requestLimit)
    throw new Error('The sanitized document exceeds the 1 MiB gateway limit.');
  return clean;
}

export type Current = {
  snapshot: ContextBackupPayload;
  providers: Provider[];
  instances: InstanceSummary[];
};

export function activeNames({ providers, instances }: Current) {
  return {
    providers: providers
      .filter((item) => !item.baseline && item.running)
      .map((item) => item.name)
      .sort(),
    instances: instances
      .filter((item) => !item.baseline && item.running)
      .map((item) => item.id)
      .sort(),
  };
}

export function reviewContext(current: Current) {
  return JSON.stringify([
    current.snapshot,
    activeNames(current),
    current.providers.map((p) => [p.name, p.revision, p.credentialsConfigured, p.pendingStop]),
    current.instances.map((i) => [i.id, i.originId, i.pendingStop, i.openOrders]),
  ]);
}

export function previewImpact(current: Current, next: ContextBackupPayload) {
  const dynamic = current.snapshot;
  const upcoming = new Map(next.providers.map((item) => [item.name, item.adapter]));
  const instances = new Set(next.lambdas.map((item) => item.id));
  const baseline = new Set(current.providers.filter((p) => p.baseline).map((p) => p.name));
  const missing = new Set<string>();
  for (const spec of next.lambdas)
    for (const name of Object.keys(spec.scope)) {
      if (!upcoming.has(name) && !baseline.has(name)) missing.add(name);
    }
  return {
    active: activeNames(current),
    starting: current.providers
      .filter((p) => !p.baseline && p.status === 'starting')
      .map((p) => p.name),
    unsettled: current.instances.filter((i) => !i.baseline && i.openOrders > 0).map((i) => i.id),
    pending: [
      ...current.instances.filter((i) => i.pendingStop).map((i) => i.id),
      ...current.providers.filter((p) => p.pendingStop).map((p) => p.name),
    ],
    credentials: current.providers
      .filter((p) => !p.baseline && p.credentialsConfigured)
      .map((p) => p.name),
    removeProviders: dynamic.providers.map((p) => p.name).filter((name) => !upcoming.has(name)),
    removeInstances: dynamic.lambdas.map((item) => item.id).filter((id) => !instances.has(id)),
    changedAdapters: dynamic.providers
      .filter((p) => upcoming.has(p.name) && upcoming.get(p.name) !== p.adapter)
      .map((p) => p.name),
    live: next.lambdas
      .filter((item) => item.strategy.config.dry_run === false)
      .map((item) => item.id),
    missing: Array.from(missing),
  };
}
