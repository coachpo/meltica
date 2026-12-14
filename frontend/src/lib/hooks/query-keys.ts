import type { QueryClient, QueryKey } from '@tanstack/react-query';

// Prefixes group all projections of the same runtime. A context replacement
// must also invalidate inactive detail pages and every filtered usage query.
const runtime = ['runtime'] as const;
const strategies = [...runtime, 'strategies'] as const;
const providers = [...runtime, 'providers'] as const;
const drafts = ['connection-drafts'] as const;
const instances = [...runtime, 'instances'] as const;

const markets = ['markets'] as const;
const archivePages = () => [...markets, 'events'] as const;
const archiveWindow = (window: object) => [...archivePages(), window] as const;
const transferIndexes = ['transfers', 'index'] as const;

export const queryKeys = {
  approval: (dialog: string) => ['operator-review', dialog] as const,
  journal: () => [...runtime, 'journal'] as const,
  journalOrders: (filters: object) => [...runtime, 'journal', 'orders', filters] as const,
  journalExecutions: (id: string, offset: number, limit: number) =>
    [...runtime, 'journal', 'executions', id, offset, limit] as const,
  transferStatus: () => ['transfer-availability'] as const,
  transfers: () => ['transfers'] as const,
  transferInbox: () => ['transfers', 'tab-receipts'] as const,
  transferImpact: (names: string[], dialog: string, generation: number, access: number) =>
    ['transfers', 'impact', names, dialog, generation, access] as const,
  transferIndexes: () => transferIndexes,
  transferIndex: (filter: object) => [...transferIndexes, filter] as const,
  transfer: (id: string) => ['transfers', 'attempt', id] as const,
  simulations: () => ['simulations'] as const,
  simulationIndex: () => ['simulations', 'index'] as const,
  simulationPage: (search: object) => ['simulations', 'index', search] as const,
  simulation: (id: string) => ['simulations', 'report', id] as const,
  paperOrder: (id: string) => ['simulations', 'manual-order', id] as const,
  marketRoot: () => markets,
  markets: (filters: object) => [...markets, 'instruments', filters] as const,
  market: (key: string) => [...markets, 'instrument', key] as const,
  families: (scope: object) => [...markets, 'families', scope] as const,
  quote: (key: string) => [...markets, 'quote', key] as const,
  inventory: () => [...markets, 'inventory'] as const,
  archivePages,
  archiveWindow,
  marketEvents: (window?: object, cursor?: object) =>
    [...archiveWindow(window ?? {}), cursor ?? {}] as const,
  jobs: () => [...markets, 'jobs'] as const,
  strategies: () => strategies,
  strategy: (name: string) => [...strategies, 'summary', name] as const,
  strategyModules: (filters?: object) => [...strategies, 'modules', filters ?? {}] as const,
  strategyModule: (id: string) => [...strategies, 'module', id] as const,
  privateModule: (id: string) => [...strategies, 'private', 'module', id] as const,
  privateStrategies: () => [...strategies, 'private'] as const,
  strategyModuleSource: (id: string) => [...strategies, 'private', 'installed', id] as const,
  sourceList: () => [...strategies, 'private', 'sources'] as const,
  sourceSnapshot: (id: string) => [...strategies, 'private', 'sources', id] as const,
  sourceScript: (id: string, commit: string, hash: string) =>
    [...strategies, 'private', 'sources', id, commit, hash] as const,
  strategyModuleUsage: (selector: string, filters?: object) =>
    [...strategies, 'usage', selector, filters ?? {}] as const,
  strategyRegistry: () => [...strategies, 'registry'] as const,
  adapters: () => ['adapters'] as const,
  adapter: (name: string) => ['adapters', name] as const,
  connectionDrafts: () => drafts,
  connectionDraft: (access: number, name?: string, revision?: string, preset?: string) =>
    [...drafts, access, name, revision, preset] as const,
  providers: () => providers,
  provider: (
    name: string | undefined,
    catalog?: { revision: string; instrumentRevision?: string; status: string },
  ) => [...providers, name, 'detail', catalog] as const,
  providerBalances: (name: string, filters?: object) =>
    [...providers, name, 'balances', filters ?? {}] as const,
  instances: () => instances,
  instance: (id: string) => [...instances, 'detail', id] as const,
  instanceOrders: (id: string, filters?: object) =>
    [...instances, 'orders', id, filters ?? {}] as const,
  instanceExecutions: (id: string, filters?: object) =>
    [...instances, 'executions', id, filters ?? {}] as const,
  instanceBalances: (names: string[], limit: number) =>
    [...instances, 'balances', names, limit] as const,
  riskLimits: () => [...runtime, 'risk'] as const,
  // Only a new control read can clear an explicit unverified result.
  contextStatus: () => ['context-status'] as const,
  contextBackup: () => [...runtime, 'snapshot'] as const,
};

export async function restartQueries(client: QueryClient, queryKey: QueryKey) {
  // On first load a refetch alone reuses the pending read, even when it
  // predates the mutation. Do not let it become a post-write snapshot.
  await client.cancelQueries({ queryKey });
  return client.invalidateQueries({ queryKey });
}

export function invalidateRuntime(client: QueryClient) {
  return restartQueries(client, runtime);
}
