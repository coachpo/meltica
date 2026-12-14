import { canonicalHash, isStrategyPart, moduleKey } from '@/lib/strategy-selector';
import type {
  InstanceSummary,
  StrategyDiagnostic,
  StrategyModuleSummary,
  StrategyRefreshRequest,
  StrategyRefreshResult,
  StrategyRegistryExport,
} from '@/lib/types';

export type RefreshScope = Omit<StrategyRefreshRequest, 'registryRevision'>;

export const STRATEGY_MODULE_TEMPLATE = `module.exports = {
  metadata: {
    name: "trade-observer",
    tag: "v1.0.0",
    displayName: "Trade observer",
    description: "Logs each trade for the assigned symbols.",
    config: [
      { name: "prefix", type: "string", default: "Trade", required: false }
    ],
    events: ["Trade"]
  },
  create(env) {
    return {
      onTrade(_ctx, event, _payload, price) {
        env.helpers.log(env.config.prefix || "Trade", event.provider, event.symbol, price);
      }
    };
  }
};
`;

export function nextValidationFeedbackAfterEdit(
  diagnostics: StrategyDiagnostic[],
  error: string | null,
) {
  return diagnostics.length || error ? { diagnostics: [], error: null } : { diagnostics, error };
}

type Version = Pick<
  StrategyModuleSummary['revisions'][number],
  'tag' | 'contract' | 'origin' | 'path'
>;

function sameVersion(before: Version, after: Version) {
  const a = before.origin,
    b = after.origin;
  return (
    before.path === after.path &&
    before.tag === after.tag &&
    before.contract === after.contract &&
    (a.kind === 'local'
      ? b.kind === 'local'
      : b.kind === 'git' &&
        a.id === b.id &&
        a.commit === b.commit &&
        a.ref === b.ref &&
        a.name === b.name)
  );
}

function aliasesByHash(aliases?: Record<string, string>) {
  const grouped = new Map<string, Set<string>>();
  for (const [alias, hash] of Object.entries(aliases ?? {})) {
    const tags = grouped.get(hash) ?? new Set<string>();
    tags.add(alias);
    grouped.set(hash, tags);
  }
  return grouped;
}

// Revisions and aliases are different axes. A source may introduce any
// number of pins without moving latest, or only retarget existing labels.
function compare(registry: StrategyRegistryExport, name: string, current?: StrategyModuleSummary) {
  const entry = Object.hasOwn(registry.registry, name) ? registry.registry[name] : undefined;
  const loaded = new Map(current?.revisions.map((v) => [v.hash, v]));
  const staged = new Map(Object.entries(entry?.hashes ?? {}));
  const previous = aliasesByHash(current?.tagAliases),
    next = aliasesByHash(entry?.tags);
  const ids = new Set([...staged.keys(), ...loaded.keys()]);
  // A reserved publisher name with no revisions isn't an unloaded module.
  if (!ids.size && !current) return;
  const revisions = [...ids].flatMap((hash) => {
    const before = loaded.get(hash),
      after = staged.get(hash);
    const from = previous.get(hash),
      to = next.get(hash);
    const assigned = Array.from(to ?? [])
      .filter((label) => !from?.has(label))
      .sort();
    const detached = Array.from(from ?? [])
      .filter((label) => !to?.has(label))
      .sort();
    const modified = !!before && !!after && !sameVersion(before, after);
    if (before && after && !modified && !assigned.length && !detached.length) return [];
    return [{ hash, before, after, assigned, detached, modified }];
  });
  const accessChanged =
    !!current && !!staged.size && Boolean(entry?.owner) !== current.sourceRestricted;
  if (!revisions.length && !accessChanged) return;
  return {
    name,
    hash: entry?.tags.latest,
    active: current?.tagAliases.latest,
    revisions,
    accessChanged,
  };
}

export type CatalogChange = NonNullable<ReturnType<typeof compare>>;

export function matchesRegistry(registry: StrategyRegistryExport, item: StrategyModuleSummary) {
  return !compare(registry, item.name, item);
}

export function previewStaged(registry: StrategyRegistryExport, catalog: StrategyModuleSummary[]) {
  const loaded = new Map(catalog.map((item) => [item.name, item]));
  const names = new Set([...Object.keys(registry.registry), ...loaded.keys()]);
  return [...names].sort().flatMap((name) => compare(registry, name, loaded.get(name)) ?? []);
}

export function scopeKey(items: InstanceSummary[]) {
  return JSON.stringify(
    items
      .map((i) => [
        i.id,
        i.originId,
        i.strategyIdentifier,
        i.strategyTag,
        i.strategySelector,
        i.strategyHash,
        i.running,
        i.openOrders,
        i.pendingStop,
        i.dryRun,
        i.providers,
        i.aggregatedSymbols,
      ])
      .sort(([a], [b]) => String(a).localeCompare(String(b))),
  );
}

function list(text: string) {
  return [
    ...new Set(
      text
        .split(/[\n,]/)
        .map((value) => value.trim())
        .filter(Boolean),
    ),
  ];
}

export function refreshTargets(selectors: string, hashes: string, preset = ''): RefreshScope {
  const targets = preset && selectors === preset ? [preset] : list(selectors);
  const digests = list(hashes).map((value) => {
    const hash = canonicalHash(value);
    if (!hash) throw new Error('Use a complete SHA-256 digest for each hash.');
    return hash;
  });
  const strategies: string[] = [];
  for (const raw of targets) {
    const bare = canonicalHash(raw);
    if (bare) {
      digests.push(bare);
      continue;
    }
    const match = /^([^:@]+)(?:([:@])(.+))?$/.exec(raw);
    if (
      !match ||
      !isStrategyPart(match[1]) ||
      (match[2] === '@' && !canonicalHash(match[3])) ||
      (match[2] === ':' && !isStrategyPart(match[3]))
    )
      throw new Error('Use a strategy name, name:tag or name@hash.');
    const name = moduleKey(match[1]);
    strategies.push(
      match[2] === '@'
        ? name + '@' + canonicalHash(match[3])
        : name + (match[2] ? ':' + match[3] : ''),
    );
  }
  if (!strategies.length && !digests.length)
    throw new Error('Enter at least one selector or revision hash for a targeted refresh.');
  return { strategies: [...new Set(strategies)], hashes: [...new Set(digests)] };
}

function refreshKeys(
  item: Pick<InstanceSummary, 'strategyIdentifier' | 'strategyHash' | 'strategySelector'>,
) {
  const keys = [item.strategyIdentifier, item.strategyHash, item.strategySelector];
  if (item.strategyIdentifier === item.strategySelector)
    keys.push(item.strategyIdentifier + ':latest');
  return keys;
}
export function affected(instances: InstanceSummary[], targets?: RefreshScope) {
  if (!targets) return instances;
  const keys = new Set([...(targets.hashes ?? []), ...(targets.strategies ?? [])]);
  if (!keys.size) return instances;
  return instances.filter((item) => refreshKeys(item).some((key) => keys.has(key)));
}

// The exported manifest includes staged aliases, unlike the loaded
// metadata endpoint. Resolve only the selector saved on this instance.
export function proposedPin(
  item: Pick<InstanceSummary, 'strategyIdentifier' | 'strategySelector'>,
  manifest: StrategyRegistryExport['registry'],
) {
  const name = item.strategyIdentifier;
  const selector = item.strategySelector;
  if (!Object.hasOwn(manifest, name)) return;
  const entry = manifest[name];
  let hash = canonicalHash(selector);
  if (!hash) {
    if (selector.startsWith(name + '@')) hash = canonicalHash(selector.slice(name.length + 1));
    else {
      const tag =
        selector === name
          ? 'latest'
          : selector.startsWith(name + ':')
            ? selector.slice(name.length + 1)
            : '';
      if (Object.hasOwn(entry.tags, tag)) hash = entry.tags[tag];
    }
  }
  return hash && Object.hasOwn(entry.hashes, hash) ? hash : undefined;
}

// Each instance yields one outcome even when several selectors include it.
// The gateway reports each remaining normalized selector once, without a pin.
export function reviewedOutcomes(
  items: ReadonlyArray<
    Pick<
      InstanceSummary,
      'id' | 'strategyIdentifier' | 'strategySelector' | 'strategyHash' | 'strategyTag'
    >
  >,
  manifest: StrategyRegistryExport['registry'],
  target?: RefreshScope,
): StrategyRefreshResult[] {
  const unused = new Set([...(target?.strategies ?? []), ...(target?.hashes ?? [])]);
  const rows: StrategyRefreshResult[] = items.map((item) => {
    for (const key of refreshKeys(item)) unused.delete(key);
    const name = item.strategyIdentifier;
    const hash = proposedPin(item, manifest);
    const same =
      hash === item.strategyHash && manifest[name]?.hashes[hash]?.tag === item.strategyTag;
    return {
      selector: item.strategySelector,
      strategy: name,
      previousHash: item.strategyHash,
      hash: hash ?? item.strategyHash,
      instances: [item.id],
      reason: !hash ? 'retired' : same ? 'alreadyPinned' : 'refreshed',
    };
  });
  for (const selector of unused) rows.push({ selector, reason: 'unmatched' });
  return rows;
}
