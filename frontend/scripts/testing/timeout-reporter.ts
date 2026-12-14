import { basename } from 'node:path';
import type { Location, Reporter, TestCase, TestResult, TestStep } from '@playwright/test/reporter';

type Step = Pick<TestStep, 'location' | 'category' | 'duration'> & { steps: Step[] };

function site({ file, line, column }: Location) {
  return `${basename(file)}:${line}:${column}`;
}

// The test deadline can win before the pending operation reports its own
// error. Step titles and parameters can contain form input or headers.
export function recentActions(steps: Step[]) {
  const calls: string[] = [];
  function visit(step: Step) {
    if (step.category === 'hook' || step.category === 'fixture') return;
    if (step.location && (step.category === 'pw:api' || step.category === 'expect')) {
      const elapsed = step.duration < 0 ? 'unfinished' : `${step.duration}ms`;
      calls.push(`${site(step.location)} ${step.category} ${elapsed}`);
    }
    step.steps.forEach(visit);
  }
  steps.forEach(visit);
  return calls.slice(-4);
}

export default class TimeoutReporter implements Reporter {
  onTestEnd(test: TestCase, result: TestResult) {
    if (result.status !== 'timedOut') return;
    const actions = recentActions(result.steps);
    if (actions.length)
      console.error(`Timeout at ${site(test.location)}; last test actions:\n  ${actions.join('\n  ')}`);
  }
}
