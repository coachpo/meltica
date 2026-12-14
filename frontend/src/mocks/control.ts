import { readDocument } from '@/lib/document';
import { registryHandlers } from './registry';
import { http, HttpResponse } from 'msw';
import type { ContextStatus, RiskConfig, RiskState, RestoreRejected } from '@/lib/types';
import { riskConfigSchema } from '@/lib/api/schemas';

export function controlHandlers({
  context = { contextState: 'ready' },
  cleanupIncomplete = false,
  restoreFailure,
}: {
  context?: ContextStatus;
  cleanupIncomplete?: boolean;
  restoreFailure?: RestoreRejected['error'];
} = {}) {
  const blocked = context.contextState !== 'ready';
  const root = 'http://127.0.0.1:8880/risk';
  let version = 1;
  let changes = 0;
  let state: RiskState = {
    halted: false,
    circuitBreakerOpen: false,
    breachCount: 0,
    revision: 'gate-a',
    cause: 'active',
    reservations: 0,
    unconfirmed: 0,
    pendingProjections: 0,
  };
  let limits: RiskConfig = {
    maxPositionSize: '10',
    maxNotionalValue: '1000',
    notionalCurrency: 'USD',
    orderThrottle: 2,
    orderBurst: 1,
    maxConcurrentOrders: 3,
    priceBandPercent: 1,
    allowedOrderTypes: ['Limit'],
    killSwitchEnabled: true,
    maxRiskBreaches: 3,
    circuitBreaker: { enabled: true, threshold: 4, cooldown: '1m30s' },
    preTrade: {
      orders: [],
      maxSignalAge: '',
      maxPriceAge: '',
      maxBalanceAge: '',
      maxThrottleWait: '',
    },
  };
  const unavailable = () =>
    HttpResponse.json(
      context.contextState === 'change_unverified'
        ? {
            status: 'error',
            error: 'context_change_unverified',
            message:
              'configuration write outcome unverified; check the database before restarting the gateway',
            details: context,
          }
        : {
            status: 'error',
            error: 'context_restore_unverified',
            message:
              'context restore outcome unverified; check the database before restarting the gateway',
          },
      { status: 503 },
    );
  const current = () => 'control-' + changes + '.' + state.revision;
  const precondition = (request: Request, advance = true) => {
    if (blocked) return unavailable();
    const frozen = request.headers.get('X-Meltica-Revision');
    if (!frozen)
      return HttpResponse.json(
        { error: 'read the control revision before reviewing this change' },
        { status: 428 },
      );
    if (frozen !== current())
      return HttpResponse.json(
        { error: 'gateway state changed; review this action again' },
        { status: 412 },
      );
    if (advance) changes++;
  };
  const snapshot = () => ({ state, limits, manualControl: true });
  const allowed = (r: Request) => r.headers.get('authorization') === 'Bearer test-tab';
  const denied = () =>
    HttpResponse.json({ error: 'missing or invalid bearer token' }, { status: 401 });
  return [
    ...registryHandlers(
      (r, step = 'write') =>
        !allowed(r) ? denied() : step === 'read' ? undefined : precondition(r, step === 'write'),
      cleanupIncomplete,
    ),
    http.get('http://127.0.0.1:8880/control/revision', () =>
      HttpResponse.json({ revision: current(), ...context }),
    ),
    ...(blocked
      ? [
          http.get('http://127.0.0.1:8880/context/backup', unavailable),
          http.post('http://127.0.0.1:8880/context/backup', ({ request }) =>
            allowed(request) ? unavailable() : denied(),
          ),
        ]
      : []),
    ...(restoreFailure && !blocked
      ? [
          http.post('http://127.0.0.1:8880/context/backup', ({ request }) => {
            if (!allowed(request)) return denied();
            const conflict = precondition(request);
            if (conflict) return conflict;
            return HttpResponse.json(
              {
                status: 'error',
                error: restoreFailure,
                message:
                  restoreFailure === 'context_not_applied'
                    ? 'context persistence failed'
                    : 'restore failed; at least one previous instance could not resume, verify stopped instances',
              } satisfies RestoreRejected,
              { status: 500 },
            );
          }),
        ]
      : []),
    http.get(root + '/limits', () => HttpResponse.json(snapshot())),
    http.put(root + '/limits', async ({ request }) => {
      if (!allowed(request)) return denied();
      const conflict = precondition(request, false);
      if (conflict) return conflict;
      let body: unknown;
      try {
        body = readDocument(await request.text());
      } catch {
        return HttpResponse.json({ error: 'invalid limits' }, { status: 400 });
      }
      const parsed = riskConfigSchema.safeParse(body);
      if (!parsed.success) return HttpResponse.json({ error: 'invalid limits' }, { status: 400 });
      if (JSON.stringify(limits) !== JSON.stringify(parsed.data))
        state = { ...state, revision: 'gate-' + ++version };
      limits = parsed.data;
      return HttpResponse.json({ ...snapshot(), status: 'updated' });
    }),
    http.post(root + '/:action', async ({ params, request }) => {
      if (!allowed(request)) return denied();
      const body = (await request.json()) as {
        confirm?: boolean;
        revision?: string;
        provider?: string;
      };
      if (!body.confirm)
        return HttpResponse.json({ error: 'confirmation required' }, { status: 400 });
      if (params.action === 'reconcile')
        return HttpResponse.json({
          provider: body.provider,
          revision: body.revision,
          checked: 1700000000000,
          unresolved: 1,
          orders: [
            {
              provider: body.provider,
              clientOrderId: 'unconfirmed-42',
              symbol: 'BTC-USDT',
              state: 'PENDING',
              issue: 'lookup_unverified',
            },
          ],
        });
      if (params.action === 'resume') {
        const conflict = precondition(request);
        if (conflict) return conflict;
      }
      if (params.action === 'halt') {
        state = { ...state, halted: true, cause: 'manual', revision: 'gate-' + ++version };
      } else if (params.action === 'resume' && state.halted && state.revision === body.revision) {
        state = {
          ...state,
          halted: false,
          cause: 'active',
          breachCount: 0,
          revision: 'gate-' + ++version,
        };
      } else {
        return HttpResponse.json(
          { error: 'risk: order gate changed; review its current state' },
          { status: 409 },
        );
      }
      return HttpResponse.json(state);
    }),
  ];
}
