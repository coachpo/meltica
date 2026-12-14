import type { Message } from './locale';
import type { RiskConfig, RiskState } from './types';

// The cause comes from the gateway. A stored limit, the last refusal
// and the current breach count cannot explain an earlier or manual stop.
export const haltCauses = {
  manual: {
    title: 'Manual halt',
    guidance: 'Review running strategies and open orders before resuming.',
  },
  automatic: {
    title: 'Automatic halt',
    guidance:
      'Check recorded breaches and exposure limits. A fill can trigger a halt below the count threshold.',
  },
  interrupted: {
    title: 'Interrupted session or account handoff',
    guidance: 'Reconcile orders and check balances before resuming.',
  },
  cooldown: {
    title: 'Circuit breaker open',
    guidance: 'The gateway is blocking new orders. Check again when the cooldown ends.',
  },
  projecting: {
    title: 'Waiting for ledger verification',
    guidance:
      'This is a temporary ledger block. Running strategies may send orders as soon as it clears.',
  },
  unavailable: {
    title: 'Gate storage unavailable',
    guidance: 'Verify the database and restart the gateway to recover the order gate.',
  },
} as const satisfies Record<
  Exclude<RiskState['cause'], 'active'>,
  { title: Message; guidance: Message }
>;

export function haltTakesPriority({
  killSwitchEnabled,
  maxRiskBreaches,
  circuitBreaker,
}: RiskConfig) {
  return (
    killSwitchEnabled &&
    maxRiskBreaches > 0 &&
    circuitBreaker.enabled &&
    maxRiskBreaches <= circuitBreaker.threshold
  );
}
