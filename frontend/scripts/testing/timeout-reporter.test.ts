// @vitest-environment node
import { expect, it } from 'vitest';
import { recentActions } from './timeout-reporter';

const action = (line: number, duration: number) => ({
  category: 'pw:api',
  title: 'Fill private input',
  params: { value: 'private value' },
  location: { file: '/workspace/tests/example.test.ts', line, column: 7 },
  duration,
  steps: [],
});

it('keeps the unfinished call inside a step, not the later teardown or user input', () => {
  const calls = recentActions([
    { category: 'fixture', duration: 100, steps: [action(1, 100)] },
    { ...action(2, 0), category: 'expect' },
    { category: 'test.step', duration: -1, steps: [action(3, -1)] },
    { category: 'hook', duration: 12, steps: [action(4, 12)] },
  ]);
  expect(calls).toEqual(['example.test.ts:2:7 expect 0ms', 'example.test.ts:3:7 pw:api unfinished']);
});

it('bounds output even when teardown has already settled the timed-out action', () => {
  const calls = recentActions(Array.from({ length: 10 }, (_, i) => action(i, i === 9 ? 29500 : 1)));
  expect(calls).toHaveLength(4);
  expect(calls.at(-1)).toBe('example.test.ts:9:7 pw:api 29500ms');
});
