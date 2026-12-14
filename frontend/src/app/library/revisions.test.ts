import { validAlias } from '@/lib/strategy-selector';
import { expect, it } from 'vitest';
import type {
  StrategyDiagnostic,
  StrategyModuleSummary,
  StrategyRegistryExport,
} from '@/lib/types';
import {
  STRATEGY_MODULE_TEMPLATE,
  nextValidationFeedbackAfterEdit,
  previewStaged,
  proposedPin,
  refreshTargets,
  reviewedOutcomes,
} from './revisions';

const source = { origin: { kind: 'local' }, contract: 1 } as const;

it('includes the required metadata and clears stale diagnostics on editing', () => {
  for (const key of ['metadata', 'tag', 'displayName', 'events', 'config'])
    expect(STRATEGY_MODULE_TEMPLATE).toContain(key);
  const diagnostics: StrategyDiagnostic[] = [
    { stage: 'validation', message: 'displayName required' },
  ];
  expect(nextValidationFeedbackAfterEdit(diagnostics, 'Metadata validation failed')).toEqual({
    diagnostics: [],
    error: null,
  });
  const empty: StrategyDiagnostic[] = [];
  const identity = nextValidationFeedbackAfterEdit(empty, null);
  expect(identity.diagnostics).toBe(empty);
  expect(identity.error).toBeNull();
});

it('compares removed and staged aliases, revisions and strategies in both directions', () => {
  const hash = 'sha256:' + '1'.repeat(64);
  const tags = { latest: hash, stable: hash };
  const revision = { ...source, tag: 'v1', path: 'x/v1/x.js' };
  const summary: StrategyModuleSummary = {
    sourceRestricted: false,
    ...source,
    name: 'x',
    file: 'x.js',
    path: revision.path,
    size: 10,
    metadata: { name: 'x', displayName: 'x', events: ['Trade'], config: [] },
    selectedRevisionTag: 'v1',
    selectedRevisionHash: hash,
    tags: Object.keys(tags),
    tagAliases: { ...tags },
    revisions: [{ ...revision, hash, size: 10 }],
  };
  const data: StrategyRegistryExport = {
    registryRevision: 'review',
    registry: { x: { hashes: { [hash]: revision }, tags: { ...tags } } },
    usage: [],
  };
  expect(previewStaged(data, [summary])).toEqual([]);
  data.registry.x.owner = {
    kind: 'git',
    id: 'a15f8683-cee4-4265-b362-e7e00ae9fe99',
    name: 'Source',
    ref: 'HEAD',
    commit: '1'.repeat(40),
  };
  expect(previewStaged(data, [summary])).toHaveLength(1);
  expect(previewStaged(data, [{ ...summary, sourceRestricted: true }])).toEqual([]);
  delete data.registry.x.owner;
  expect(previewStaged(data, [])[0].active).toBeUndefined();
  expect(
    previewStaged({ registryRevision: 'empty', registry: {}, usage: [] }, [summary])[0].hash,
  ).toBeUndefined();
  delete data.registry.x.tags.stable;
  expect(previewStaged(data, [summary])).toHaveLength(1);
  data.registry.x.tags.stable = 'other';
  expect(previewStaged(data, [summary])).toHaveLength(1);
  data.registry.x.tags.stable = hash;
  data.registry.x.hashes.unloaded = { ...revision, tag: 'fresh', contract: 2 };
  expect(previewStaged(data, [summary])).toHaveLength(1);
  data.registry.x.tags.dev = 'unloaded';
  const [change] = previewStaged(data, [summary]);
  expect(change.active).toBe(hash);
  expect(change.hash).toBe(hash);
  expect(change.revisions).toMatchObject([
    { hash: 'unloaded', after: { tag: 'fresh', contract: 2 }, assigned: ['dev'], detached: [] },
  ]);
  data.registry.x.tags.stable = 'unloaded';
  expect(previewStaged(data, [summary])[0].revisions).toEqual(
    expect.arrayContaining([
      expect.objectContaining({ hash: 'unloaded', assigned: ['dev', 'stable'] }),
      expect.objectContaining({ hash, detached: ['stable'] }),
    ]),
  );
  const retired = {
    owner: {
      kind: 'git',
      id: 'a15f8683-cee4-4265-b362-e7e00ae9fe99',
      name: 'Source',
      ref: 'HEAD',
      commit: '1'.repeat(40),
    },
    tags: {},
    hashes: {},
  } as const;
  expect(previewStaged({ ...data, registry: { x: retired } }, [])).toEqual([]);
  expect(
    previewStaged({ ...data, registry: { x: retired } }, [summary])[0].revisions,
  ).toMatchObject([{ hash, after: undefined, detached: ['latest', 'stable'] }]);
});

it('does not split a preselected module name into a wider scope', () => {
  expect(refreshTargets('foo,bar', '', 'foo,bar').strategies).toEqual(['foo,bar']);
  expect(refreshTargets('foo,bar', '').strategies).toEqual(['foo', 'bar']);
  expect(() => refreshTargets(' ,\n ', '')).toThrow('targeted refresh');
});

it('previews precise floating aliases, fixed content pins and removals from the staged catalog', () => {
  const old = 'sha256:' + '1'.repeat(64);
  const next = 'sha256:' + '2'.repeat(64);
  const manifest = {
    demo: {
      tags: { latest: next, Review: old },
      hashes: {
        [old]: { ...source, tag: 'v1', path: 'p1' },
        [next]: { ...source, tag: 'v2', path: 'p2' },
      },
    },
  };
  const resolve = (strategySelector: string) =>
    proposedPin({ strategyIdentifier: 'demo', strategySelector }, manifest);
  expect(resolve('demo')).toBe(next);
  expect(resolve('demo:latest')).toBe(next);
  expect(resolve('demo:Review')).toBe(old);
  expect(resolve('demo:review')).toBeUndefined();
  expect(resolve('demo@' + old)).toBe(old);
  expect(resolve('demo:constructor')).toBeUndefined();
  expect(resolve('other:Review')).toBeUndefined();
  expect(resolve('demo@sha256:' + '3'.repeat(64))).toBeUndefined();
  expect(resolve(old)).toBe(old);
});

it('recognizes only aliases that round trip without a gateway or URL normalization', () => {
  for (const tag of ['latest\u0085', '\u0085latest', 'latest\ufeff', 'latest ', '\uD800']) {
    expect(validAlias('probe', tag)).toBe(false);
    const selector = 'probe:' + tag;
    expect(() => refreshTargets(selector, '', selector)).toThrow();
  }
  expect(refreshTargets('probe:稳定', '')).toEqual({ strategies: ['probe:稳定'], hashes: [] });
});

it('binds the intended outcome per instance and retains only genuinely unmatched targets', () => {
  const old = 'sha256:' + '1'.repeat(64),
    next = 'sha256:' + '2'.repeat(64);
  const registry = {
    demo: {
      tags: { latest: next, Review: old },
      hashes: {
        [old]: { ...source, tag: 'v1', path: 'x' },
        [next]: { ...source, tag: 'v2', path: 'y' },
      },
    },
  };
  const base = { strategyIdentifier: 'demo', strategyTag: 'v1', strategyHash: old };
  const reviewed = reviewedOutcomes(
    [
      { ...base, id: 'a', strategySelector: 'demo' },
      { ...base, id: 'b', strategySelector: 'demo:Review' },
      { ...base, id: 'c', strategySelector: 'demo:gone' },
    ],
    registry,
    { strategies: ['demo', 'demo:latest', 'demo:gone', 'sha256:unused'], hashes: [old, next] },
  );
  expect(reviewed).toEqual([
    {
      selector: 'demo',
      strategy: 'demo',
      instances: ['a'],
      hash: next,
      previousHash: old,
      reason: 'refreshed',
    },
    {
      selector: 'demo:Review',
      strategy: 'demo',
      instances: ['b'],
      hash: old,
      previousHash: old,
      reason: 'alreadyPinned',
    },
    {
      selector: 'demo:gone',
      strategy: 'demo',
      instances: ['c'],
      hash: old,
      previousHash: old,
      reason: 'retired',
    },
    { selector: 'sha256:unused', reason: 'unmatched' },
    { selector: next, reason: 'unmatched' },
  ]);
});
