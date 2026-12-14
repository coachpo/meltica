import { decimalKey } from '@/lib/numeric';
import { durationNanos } from '@/lib/duration';
import { confirmedOperation } from './errors';
import { controlHeaders } from './control';
import type {
  Reconciliation,
  RiskState,
  RiskConfig,
  RiskSnapshot,
  RiskUpdateResponse,
} from '@/lib/types';
import { requestJson } from './http';
import {
  riskStateSchema,
  reconciliationSchema,
  riskConfigSchema,
  riskSnapshotSchema,
  riskUpdateResponseSchema,
} from './schemas';

export function fetchRiskLimits(signal?: AbortSignal): Promise<RiskSnapshot> {
  return requestJson({
    path: '/risk/limits',
    signal,
    expectedStatus: 200,
    controlDocument: true,
    schema: riskSnapshotSchema,
  });
}

// The same strict schema supplies field order for request and response.
function policyKey(c: RiskConfig) {
  const ns = (text: string) => (text ? durationNanos(text)?.toString() : '0');
  const pre = c.preTrade;
  const seen = new Set<string>();
  return JSON.stringify({
    ...c,
    maxPositionSize: decimalKey(c.maxPositionSize),
    maxNotionalValue: decimalKey(c.maxNotionalValue),
    allowedOrderTypes: c.allowedOrderTypes.filter((v) => {
      const key = v.toLowerCase();
      if (seen.has(key)) return false;
      seen.add(key);
      return true;
    }),
    circuitBreaker: { ...c.circuitBreaker, cooldown: ns(c.circuitBreaker.cooldown) },
    preTrade: {
      ...pre,
      maxBalanceAge: ns(pre.maxBalanceAge),
      maxPriceAge: ns(pre.maxPriceAge),
      maxSignalAge: ns(pre.maxSignalAge),
      maxThrottleWait: ns(pre.maxThrottleWait),
      orders: pre.orders.map((row) => ({
        ...row,
        maxQuantity: decimalKey(row.maxQuantity),
        maxNotional: decimalKey(row.maxNotional),
      })),
    },
  });
}
export function updateRiskLimits(
  config: RiskConfig,
  revision: string,
  beforeSend?: () => void,
): Promise<RiskUpdateResponse> {
  const headers = controlHeaders(revision);
  const body = riskConfigSchema.parse(config);
  return confirmedOperation(
    'The limits may have changed. Check the current values before starting a new review.',
    () =>
      requestJson({
        beforeSend,
        headers,
        path: '/risk/limits',
        method: 'PUT',
        expectedStatus: 200,
        controlDocument: true,
        body,
        schema: riskUpdateResponseSchema.refine(
          (snapshot) => policyKey(snapshot.limits) === policyKey(body),
        ),
      }),
  );
}

export function isLatched(state: RiskState) {
  return state.cause === 'manual' || state.cause === 'automatic' || state.cause === 'interrupted';
}

// A prior revision can disprove a receipt but is never a precondition
// for sending an emergency halt.
export function haltOrders(previous?: string): Promise<RiskState> {
  return confirmedOperation(
    'A stop was requested. Check order admission now. Do not assume new orders are blocked.',
    () =>
      requestJson({
        path: '/risk/halt',
        method: 'POST',
        expectedStatus: 200,
        controlDocument: true,
        body: { confirm: true },
        schema: riskStateSchema.refine((s) => isLatched(s) && s.revision !== previous),
      }),
  );
}
export function resumeOrders(
  revision: string,
  controlRevision: string,
  beforeSend?: () => void,
): Promise<RiskState> {
  const headers = controlHeaders(controlRevision);
  return confirmedOperation(
    'New orders may already be possible. Check admission and the order journal before another review.',
    () =>
      requestJson({
        beforeSend,
        path: '/risk/resume',
        headers,
        method: 'POST',
        expectedStatus: 200,
        controlDocument: true,
        body: { confirm: true, revision },
        schema: riskStateSchema.refine(
          (s) => !s.halted && s.breachCount === 0 && s.revision !== revision,
        ),
      }),
  );
}
export function reconcileOrders(
  provider: string,
  revision: string,
  beforeSend?: () => void,
): Promise<Reconciliation> {
  return requestJson({
    beforeSend,
    path: '/risk/reconcile',
    method: 'POST',
    body: { confirm: true, provider, revision },
    timeoutMs: 60000,
    schema: reconciliationSchema.refine((r) => r.provider === provider && r.revision === revision),
  });
}
