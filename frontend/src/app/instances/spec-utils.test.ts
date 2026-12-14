import {
  selection,
  changedScope,
  changesOrigin,
  reviewedStrategyName,
  retainRevision,
} from '@/lib/instance-definition';
import { it, expect, afterEach } from 'vitest';
import {
  immutableError,
  emptySpec,
  draftKey,
  draftSnapshot,
  persistDraft,
  persistedDraft,
  parseInstanceSpecDraft,
} from './spec-utils';

afterEach(() => sessionStorage.clear());
it('scopes drafts to the specific editor and never writes raw credentials', () => {
  const key = draftKey('running');
  const spec = emptySpec('abc:Tag');
  spec.strategy.config.params = { API_key: 'fixture-credential' };
  persistDraft(key, { spec, mode: 'json' });
  expect(draftSnapshot(key)).not.toContain('fixture-credential');
  expect(draftSnapshot(draftKey(undefined, 'abc:Tag'))).toBeNull();
  expect(draftSnapshot(draftKey('another'))).toBeNull();
  expect(persistedDraft(draftSnapshot(key))?.mode).toBe('json');
});
it('keeps the existing alias and committed pin when editing only config', () => {
  const base = emptySpec('x:prod');
  base.strategy.hash = 'sha256:' + 'a'.repeat(64);
  const minimal = emptySpec('x');
  delete minimal.strategy.selector;
  const kept = retainRevision(minimal, base);
  expect(selection(kept.strategy)).toBe('x:prod');
  expect(kept.strategy.hash).toBe(base.strategy.hash);
  expect(retainRevision(emptySpec('x:latest'), base).strategy.hash).toBeUndefined();
  expect(
    parseInstanceSpecDraft(
      JSON.stringify({ ...base, strategy: { ...base.strategy, config: { apiKey: 'test' } } }),
      false,
    ).spec,
  ).toBeUndefined();
});

it('requires a separate start after edits that change ownership, not scope reordering', () => {
  const base = { ...emptySpec('x:latest'), running: true };
  base.scope = { first: { symbols: ['A-B', 'C-D'] }, other: { symbols: ['E-F'] } };
  const reordered = {
    ...base,
    scope: { other: base.scope.other, first: { symbols: ['C-D', 'A-B'] } },
  };
  expect(changesOrigin(base, reordered)).toBe(false);
  for (const updated of [
    { ...base, scope: { ...base.scope, first: { symbols: ['C-D'] } } },
    { ...base, scope: { other: base.scope.other } },
    { ...base, strategy: { ...base.strategy, hash: 'sha256:' + '1'.repeat(64) } },
    { ...base, strategy: emptySpec('y:latest').strategy },
  ]) {
    expect(immutableError(base, updated)).toBeUndefined();
    expect(changesOrigin(base, updated)).toBe(true);
  }
  expect(immutableError(base, { ...base, id: 'another' })).toMatch(/ID cannot change/);
});

it('reviews the same normalized symbol scope as the gateway', () => {
  const base = { ...emptySpec('logging'), id: 'same', scope: { desk: { symbols: ['BTC-USDT'] } } };
  const posted = {
    ...base,
    strategy: { ...base.strategy, identifier: 'logging:latest' },
    scope: { desk: { symbols: [' btc-usdt ', 'BTC-USDT'] } },
  };
  expect(parseInstanceSpecDraft(JSON.stringify(posted)).error).toContain('identifier');
  posted.strategy.selector = 'logging:latest';
  const parsed = parseInstanceSpecDraft(JSON.stringify(posted)).spec!;
  expect(parsed.scope.desk.symbols).toEqual(['BTC-USDT']);
  expect(changedScope(base, parsed)).toBe(false);
});

it('does not convert a conflicting JSON strategy into a different reviewed definition', () => {
  const strategy = { ...emptySpec('logging:Canary').strategy, identifier: 'momentum' };
  expect(reviewedStrategyName(strategy)).toBeUndefined();
  const result = parseInstanceSpecDraft(
    JSON.stringify({ id: 'demo', strategy, scope: { books: { symbols: ['A-B'] } } }),
  );
  expect(result.spec).toBeUndefined();
  expect(result.error).toContain('identifier');
  expect(reviewedStrategyName({ ...strategy, identifier: 'LOGGING:canary' })).toBeUndefined();
  expect(reviewedStrategyName({ ...strategy, identifier: 'LOGGING:Canary' })).toBe('logging');
  const hash = 'B'.repeat(64);
  expect(
    reviewedStrategyName({
      ...strategy,
      identifier: 'logging@' + hash,
      selector: 'logging@sha256:' + hash.toLowerCase(),
    }),
  ).toBe('logging');
  expect(reviewedStrategyName({ ...strategy, identifier: 'logging@' + hash })).toBeUndefined();
});

it('canonicalizes only module and digest spelling, never the case-sensitive tag', () => {
  const strategy = { identifier: 'ΟΣİ', selector: 'ΟΣİ:MyTag', config: { dry_run: true } };
  const result = parseInstanceSpecDraft(
    JSON.stringify({ id: 'alpha', strategy, scope: { books: { symbols: ['A-B'] } } }),
  );
  expect(result.spec?.strategy).toEqual({ ...strategy, identifier: 'οσi', selector: 'οσi:MyTag' });
  expect(emptySpec('MoMeNtUm@' + 'A'.repeat(64)).strategy.selector).toBe(
    'momentum@sha256:' + 'a'.repeat(64),
  );
});

it('retains the saved revision for a matching qualified module, never a conflicting alias', () => {
  const base = emptySpec('logging:Canary');
  base.strategy.hash = 'sha256:' + '1'.repeat(64);
  const input = emptySpec('logging:Canary');
  input.strategy.identifier = 'logging:Canary';
  expect(retainRevision(input, base).strategy.hash).toBe(base.strategy.hash);
  input.strategy.identifier = 'logging:canary';
  expect(retainRevision(input, base).strategy.hash).toBeUndefined();
  expect(reviewedStrategyName(input.strategy)).toBeUndefined();
  input.strategy.identifier = 'logging:Canary';
  input.strategy.hash = 'sha256:' + '9'.repeat(64);
  expect(retainRevision(input, base).strategy.hash).toBe(input.strategy.hash);
});
