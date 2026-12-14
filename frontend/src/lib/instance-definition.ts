import type { InstanceSpec } from './types';
import { moduleKey } from './strategy-selector';

export function selection(strategy: InstanceSpec['strategy']) {
  if (strategy.selector) return strategy.selector;
  if (/[:@]/.test(strategy.identifier)) return strategy.identifier;
  if (strategy.hash) return strategy.identifier + '@' + strategy.hash;
  if (strategy.tag) return strategy.identifier + ':' + strategy.tag;
  return strategy.identifier;
}

function canonicalReference(value: string) {
  const match = /^([^:@]+)(?::([^:@]+)|@(?:sha256:)?([a-f0-9]{64}))?$/i.exec(value.trim());
  if (!match || /^(?:sha256:)?[a-f0-9]{64}$/i.test(value.trim())) return;
  return { name: moduleKey(match[1]), tag: match[2], hash: match[3]?.toLowerCase() };
}

export function normalizedSelector(raw: string) {
  if (raw !== raw.trim()) return raw;
  const ref = canonicalReference(raw);
  if (!ref) return raw;
  if (ref.hash) return ref.name + '@sha256:' + ref.hash;
  return ref.tag ? ref.name + ':' + ref.tag : ref.name;
}

// The gateway accepts a revision in either field. Never resolve a
// different selector and then silently replace a conflicting identifier.
export function reviewedStrategyName(strategy: InstanceSpec['strategy']) {
  const id = canonicalReference(strategy.identifier);
  const ref = canonicalReference(selection(strategy));
  if (!id || id.name !== ref?.name) return;
  if ((id.tag || id.hash) && (id.tag !== ref.tag || id.hash !== ref.hash)) return;
  return id.name;
}

function sortedAssignments(spec: InstanceSpec) {
  return Object.keys(spec.scope)
    .sort()
    .map((key) => [
      key,
      [...new Set(spec.scope[key].symbols.map((x) => x.trim().toUpperCase()))].sort(),
    ]);
}

export function changedScope(base: InstanceSpec, spec: InstanceSpec) {
  return (
    moduleKey(base.strategy.identifier.split(/[:@]/)[0]) !==
      moduleKey(spec.strategy.identifier.split(/[:@]/)[0]) ||
    JSON.stringify(sortedAssignments(base)) !== JSON.stringify(sortedAssignments(spec))
  );
}
export function changesOrigin(base: InstanceSpec, spec: InstanceSpec) {
  return (
    changedScope(base, spec) ||
    base.strategy.hash !== spec.strategy.hash ||
    base.strategy.contract !== spec.strategy.contract
  );
}

// A config-only edit retains the stored selector *and* its effective
// revision. This mirrors the gateway's behavior when an alias has moved.
export function retainRevision(spec: InstanceSpec, base?: InstanceSpec): InstanceSpec {
  const s = spec.strategy;
  if (!base || s.hash || reviewedStrategyName(s) !== base.strategy.identifier) return spec;
  const implicit = !s.selector && !s.tag && !/[:@]/.test(s.identifier);
  if (!implicit && (!s.selector || s.selector !== base.strategy.selector)) return spec;
  return {
    ...spec,
    strategy: {
      ...s,
      selector: base.strategy.selector,
      hash: base.strategy.hash,
      contract: s.contract ?? base.strategy.contract,
      tag: s.tag ?? base.strategy.tag,
    },
  };
}
