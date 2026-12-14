import type { Provider, ProviderDetail } from '@/lib/types';
import { fetchProvider } from '@/lib/api/providers';
import { fetchInstances } from '@/lib/api/instances';
import { sameDependencies } from '@/lib/api/provider-receipt';
import { sameSettings } from '@/lib/settings';

export function unchanged(target: Provider, snapshot?: Provider | ProviderDetail) {
  return (
    !!snapshot &&
    target.name === snapshot.name &&
    target.identifier === snapshot.identifier &&
    target.revision === snapshot.revision &&
    target.pendingStop === snapshot.pendingStop &&
    target.baseline === snapshot.baseline &&
    target.running === snapshot.running &&
    target.status === snapshot.status &&
    target.credentialsConfigured === snapshot.credentialsConfigured &&
    sameSettings(target.settings, snapshot.settings) &&
    sameDependencies(target.dependentInstances ?? [], snapshot.dependentInstances ?? [])
  );
}

// Do not use a paused, auto-resuming query for an operator's authorization.
export async function verifyProvider(target: Provider) {
  const current = await fetchProvider(target.name);
  if (!unchanged(target, current)) throw new Error('Review the updated provider and dependencies.');
}

export async function reviewProvider(provider: Provider) {
  const [, instances] = await Promise.all([verifyProvider(provider), fetchInstances()]);
  const dependents = instances.filter((i) => i.providers.includes(provider.name));
  if (
    !sameDependencies(
      dependents.map((i) => i.id),
      provider.dependentInstances ?? [],
    )
  )
    throw new Error('Review the updated provider and dependencies.');
  return { provider, dependents };
}
