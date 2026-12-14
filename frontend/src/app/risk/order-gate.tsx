'use client';
import { useContextHold } from '@/components/context-status';

import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useId, useLayoutEffect, useRef, useState } from 'react';
import { KeyRound, OctagonPause, Play, RefreshCcw } from 'lucide-react';
import { useAccess } from '@/components/access';
import { useLocale } from '@/components/providers/locale-provider';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { Notice, QueryNotice, Timestamp } from '@/components/feedback';
import { Records } from '@/components/records';
import {
  Status,
  RiskStatus,
  ConnectionState,
  ProviderVersions,
  SelectorLabel,
} from '@/components/states';
import { Button } from '@/components/ui/button';
import { useOrderGate, useReconcileOrders } from '@/lib/hooks/use-risk';
import { useQueryClient } from '@tanstack/react-query';
import { queryKeys } from '@/lib/hooks/query-keys';
import {
  providerInventoryQuery,
  useProviderInventoryStale,
  useProvidersQuery,
} from '@/lib/hooks/use-providers';
import { fetchInstances } from '@/lib/api/instances';
import { fetchRiskLimits, isLatched } from '@/lib/api/risk';
import { useApiNotifications } from '@/lib/hooks/use-api-notifications';
import { useControlReview } from '@/lib/hooks/use-control-review';
import { connectionHref, shortHash, resourceLabel } from '@/lib/display';
import type { Provider, RiskSnapshot } from '@/lib/types';
import { verifyProvider } from '@/app/connections/provider-review';
import { haltCauses, haltTakesPriority } from '@/lib/halt-status';

function usableLatch(data?: RiskSnapshot) {
  return !!data?.manualControl && isLatched(data.state) && !data.state.pendingProjections;
}

type SnapshotProps = { data: RiskSnapshot; stale: boolean; checked: number };

export function OrderGate({
  data,
  stale,
  checked,
}: Omit<SnapshotProps, 'data'> & { data?: RiskSnapshot }) {
  const { t } = useLocale();
  const heading = useId();
  const [review, setReview] = useState<GateAction>();
  const [message, setMessage] = useState<GateReceipt>();
  const region = useRef<HTMLElement>(null);
  const read = useRef<GateReceipt>(undefined);
  useLayoutEffect(() => {
    if (review || !message || message === read.current) return;
    read.current = message;
    // The fresh snapshot may replace the triggering button a render
    // after the receipt. Return to the decision, not its inverse.
    const gate = region.current;
    if (gate && (document.activeElement === document.body || gate.contains(document.activeElement)))
      gate.focus({ preventScroll: true });
  }, [message, review]);
  const current = stale ? undefined : data;
  const state = current?.state;
  const hold = useContextHold();
  const canReset = !hold && usableLatch(current);
  // A read failure says nothing about whether an authenticated emergency
  // stop can still reach the gateway. Never require that read to send it.
  const mayStop =
    !current ||
    (current.manualControl && current.state.cause !== 'unavailable' && !isLatched(current.state));
  return (
    <>
      <section ref={region} className="sheet inset stack" tabIndex={-1} aria-labelledby={heading}>
        <div className="between">
          <h2 id={heading}>{t('Order admission')}</h2>
          <div className="cluster">
            <RiskStatus state={state} />
            {mayStop && (
              <Button variant="destructive" onClick={() => setReview({ kind: 'halt' })}>
                <OctagonPause aria-hidden />
                {t(state?.cause === 'cooldown' ? 'Hold after cooldown' : 'Stop new orders')}
              </Button>
            )}
            {data?.manualControl && isLatched(data.state) && (
              <Button
                variant="outline"
                disabled={!canReset}
                onClick={() => setReview({ kind: 'resume', revision: data.state.revision })}
              >
                <Play aria-hidden />
                {t('Resume orders')}
              </Button>
            )}
          </div>
        </div>
        {data && <GateReading data={data} stale={stale} checked={checked} />}
        <span className="sr-only" role="status">
          {state && message?.revision === state.revision && message.halted === state.halted
            ? t(message.halted ? 'Live spot orders stopped' : 'Gate restored')
            : null}
        </span>
      </section>
      {review && (
        <GateDialog
          review={review}
          current={current}
          close={() => setReview(undefined)}
          setMessage={setMessage}
        />
      )}
    </>
  );
}

function GateReading({ data, stale, checked }: SnapshotProps) {
  const { t, amount, label } = useLocale();
  const { state, limits, manualControl } = data;
  const last = state.lastDenial;
  const first = haltTakesPriority(limits);
  const halt = state.cause === 'active' ? undefined : haltCauses[state.cause];
  return (
    <>
      {stale && (
        <Notice tone="warning" announce>
          <p>{t('Current admission is unverified. The figures below are from the last check.')}</p>
          <Timestamp value={checked} />
        </Notice>
      )}
      <dl className="risk-state" aria-label={stale ? t('Last check only') : undefined}>
        {halt && (
          <div className="risk-cause">
            <dt>{t('Order gate')}</dt>
            <dd>{t(halt.title)}</dd>
          </div>
        )}
        <div>
          <dt>{t('Recorded breaches')}</dt>
          <dd className="mono">{amount(state.breachCount)}</dd>
        </div>
        <div>
          <dt>{t('Open reservations')}</dt>
          <dd className="mono">{amount(state.reservations)}</dd>
        </div>
        <div>
          <dt>{t('Awaiting confirmation')}</dt>
          <dd className="mono">{amount(state.unconfirmed)}</dd>
        </div>
        <div>
          <dt>{t('Unconfirmed projections')}</dt>
          <dd className="mono">{amount(state.pendingProjections)}</dd>
        </div>
        {state.cooldownUntil && (
          <div className="risk-cooldown">
            <dt>{t('Cooldown ends')}</dt>
            <dd>
              <Timestamp value={state.cooldownUntil} />
            </dd>
          </div>
        )}
      </dl>
      {!stale &&
        (state.halted ? (
          <Notice tone="warning">
            {t(
              'New orders are blocked. Editing limits does not reset a halt or cancel open orders.',
            )}
            {halt && state.cause !== 'cooldown' && <p>{t(halt.guidance)}</p>}
            {state.pendingProjections > 0 && state.cause !== 'projecting' && (
              <p>{t('Reconcile pending ledger updates before resuming.')}</p>
            )}
          </Notice>
        ) : (
          <p className="hint">
            {t(
              'A clear gate is not proof of trading permission. Each order still requires current feeds, verified funds and venue checks.',
            )}
          </p>
        ))}
      {first && (
        <p className="hint">
          {t(
            'Stop takes priority at breach {count}. The cooldown threshold cannot be reached first.',
            { count: limits.maxRiskBreaches },
          )}
        </p>
      )}
      {!manualControl && (
        <p className="hint">
          {t(
            'Authentication must be configured on the gateway for manual controls and reconciliation.',
          )}
        </p>
      )}
      {last && (
        <Notice tone="warning" title={t('Last denial in this process')}>
          <div className="cluster">
            <Link href={'/orders?' + new URLSearchParams({ origin: last.originId, state: 'all' })}>
              {resourceLabel(last.instance)}
            </Link>
            <Link href={connectionHref(last.provider)}>{resourceLabel(last.provider)}</Link>
            <span className="mono">{last.symbol}</span>
            <Timestamp value={last.at} />
          </div>
          <p>{label(last.reason)}</p>
        </Notice>
      )}
    </>
  );
}

type GateReceipt = Pick<RiskSnapshot['state'], 'halted' | 'revision'>;

type GateAction = { kind: 'halt' } | { kind: 'resume'; revision: string };

function GateDialog({
  review,
  current,
  close,
  setMessage,
}: {
  review: GateAction;
  current?: RiskSnapshot;
  close: () => void;
  setMessage: (state: GateReceipt | undefined) => void;
}) {
  const { t } = useLocale();
  const action = useOrderGate();
  const { notifySuccess } = useApiNotifications();
  const access = useAccess();
  const client = useQueryClient();
  const [previous] = useState(() => client.getQueryData(providerInventoryQuery.queryKey)?.rows);
  const approval = useControlReview(async () => {
    // A provider read already in flight can predate the frozen revision.
    // Replace it and refresh the same cache used for reconciliation receipts.
    const providerKey = providerInventoryQuery.queryKey;
    await client.cancelQueries({ queryKey: providerKey, exact: true });
    const [instances, controls, providers] = await Promise.all([
      fetchInstances(),
      fetchRiskLimits(),
      client.fetchQuery({
        ...providerInventoryQuery,
        staleTime: 0,
        retry: false,
        networkMode: 'always',
      }),
    ]);
    return {
      controls,
      providers: providers.rows,
      live: instances.filter((i) => i.running && !i.dryRun),
    };
  }, review.kind === 'resume');
  function blockReason() {
    if (!access.hasToken) return t('Set a gateway token before confirming.');
    if (current && !current.manualControl)
      return t(
        'Authentication must be configured on the gateway for manual controls and reconciliation.',
      );
    if (review.kind === 'halt')
      return current?.state.cause === 'unavailable'
        ? t('Verify the database and restart the gateway to recover the order gate.')
        : undefined;
    if (!current) return t('Admission is unverified. Close this review and check the gate.');
    if (!usableLatch(current) || review.revision !== current.state.revision)
      return t('The halt changed. Close this review and check the new state.');
    if (!approval.data)
      return t(
        approval.error
          ? 'Cannot confirm instance dependencies. Refresh and retry.'
          : 'Reading instances…',
      );
    const { controls } = approval.data.input;
    if (!usableLatch(controls) || controls.state.revision !== review.revision)
      return t('The halt changed. Close this review and check the new state.');
  }
  return (
    <ConfirmDialog
      configWrite={review.kind === 'resume'}
      size={review.kind === 'halt' ? 'compact' : 'default'}
      title={t(review.kind === 'halt' ? 'Stop new spot orders?' : 'Lift this halt?')}
      action={t(review.kind === 'halt' ? 'Stop new orders' : 'Resume orders')}
      summary={t(
        review.kind === 'halt'
          ? 'Stop all new live spot orders on this gateway, including orders waiting for a rate token. This stop persists across restarts.'
          : 'Clear the latch and reset the breach counter. Running live strategies may place orders immediately if all checks pass.',
      )}
      onClose={close}
      expireOnConflict={review.kind === 'resume'}
      blocked={action.isPending ? undefined : blockReason()}
      onConfirm={async (beforeSend) => {
        setMessage(undefined);
        const receipt = await action.mutateAsync(
          review.kind === 'halt'
            ? review
            : { ...review, controlRevision: approval.data!.revision, beforeSend },
        );
        // The separate read may have failed or observed a newer decision.
        setMessage({ revision: receipt.revision, halted: receipt.halted });
        const latest = client.getQueryState<RiskSnapshot>(queryKeys.riskLimits());
        if (
          latest?.status !== 'success' ||
          latest.isInvalidated ||
          latest.fetchStatus === 'paused' ||
          latest.data?.state.revision !== receipt.revision
        ) {
          notifySuccess({
            title: receipt.halted ? 'Stop request acknowledged' : 'Resume request acknowledged',
            description: ({ t }) =>
              t('Check the latest admission state. The receipt is not a current status.'),
          });
        }
      }}
    >
      {review.kind === 'resume' && (
        <>
          <QueryNotice query={approval} label={t('Instance dependencies')} />
          {approval.data && (
            <div className="stack-sm">
              <strong>
                {t('Running with live orders enabled: {count}', {
                  count: approval.data.input.live.length,
                })}
              </strong>
              {approval.data.input.live.map((i) => (
                <div key={i.originId} className="stack-sm">
                  <strong>{resourceLabel(i.id)}</strong>
                  <span>
                    <SelectorLabel item={i} /> ·{' '}
                    <code title={i.strategyHash}>{shortHash(i.strategyHash)}</code>
                  </span>
                  <span>
                    {i.providers.map(resourceLabel).join(', ')} · {i.aggregatedSymbols.join(', ')}
                  </span>
                  <span className="hint">
                    {t('Origin ID')}: <code>{i.originId}</code>
                  </span>
                </div>
              ))}
              <ProviderVersions providers={approval.data.input.providers} previous={previous} />
              <p>
                {t(
                  'A change to the gate, strategies, instances or connections requires another review.',
                )}
              </p>
            </div>
          )}
        </>
      )}
      <p>{t('This does not cancel open orders, close positions or affect local simulations.')}</p>
      <p className="hint">
        {t('Only orders from this gateway are covered. No other client is stopped.')}
      </p>
      {!access.hasToken && (
        <Button variant="outline" onClick={access.open}>
          <KeyRound aria-hidden />
          {t('Open Access')}
        </Button>
      )}
    </ConfirmDialog>
  );
}

const reconciliationEffect =
  'This check cannot lift a latched halt. If the last ledger block clears, running strategies may send new orders immediately.';

export function AccountReview({ enabled }: { enabled: boolean }) {
  const { t, label } = useLocale();
  const providers = useProvidersQuery();
  const stale = useProviderInventoryStale(providers);
  const verify = useReconcileOrders();
  const access = useAccess();
  const [target, setTarget] = useState<Provider>();
  const current = providers.data?.rows.find((p) => p.name === verify.data?.provider);
  const report =
    verify.data && current?.revision === verify.data.revision && !stale ? verify.data : undefined;
  return (
    <section id="reconcile" className="sheet stack">
      <div className="inset stack-sm">
        <div className="between">
          <h2>{t('Order reconciliation')}</h2>
          <Link href="/orders">{t('View order journal')}</Link>
        </div>
        <p className="hint measure">
          {t('Use a running spot connection with credentials to check orders, even during a halt.')}{' '}
          {t(reconciliationEffect)}
        </p>
        <QueryNotice query={providers} label={t('Providers')} />
      </div>
      {providers.data && (
        <Records
          label={t('Order reconciliation')}
          items={providers.data.rows}
          pageSize={10}
          identify={(p) => p.name}
          empty={
            <p className="muted inset">
              {t(stale ? 'Connection status not verified.' : 'No providers configured.')}
            </p>
          }
          columns={[
            {
              title: t('Provider'),
              cell: (p) => (
                <Link className="mono" href={connectionHref(p.name)}>
                  {resourceLabel(p.name)}
                </Link>
              ),
            },
            {
              title: t('Status'),
              cell: (p) =>
                stale ? (
                  <Status tone="warn">{t('Unknown')}</Status>
                ) : (
                  <ConnectionState state={p.status} pendingStop={p.pendingStop} />
                ),
            },
            {
              title: t('Order stream'),
              cell: (p) =>
                stale ? (
                  <Status tone="warn">{t('Unknown')}</Status>
                ) : (
                  <Status
                    tone={p.executionReady ? 'ok' : p.credentialsConfigured ? 'warn' : 'neutral'}
                  >
                    {t(
                      p.executionReady
                        ? 'Private stream subscribed'
                        : p.credentialsConfigured
                          ? 'Not ready'
                          : 'Public data only',
                    )}
                  </Status>
                ),
            },
            {
              title: t('Verification'),
              cell: (p) => (
                <Button
                  variant="outline"
                  size="sm"
                  disabled={
                    !enabled || !p.running || !p.credentialsConfigured || verify.isPending || stale
                  }
                  onClick={() => setTarget(p)}
                >
                  <RefreshCcw aria-hidden />
                  {t('Reconcile')}
                </Button>
              ),
            },
          ]}
        />
      )}
      {target && (
        <ConfirmDialog
          title={t('Review open orders for {name}', { name: resourceLabel(target.name) })}
          action={t('Read order status')}
          destructive={false}
          onClose={() => setTarget(undefined)}
          summary={t(
            'Check the exchange and update local order history and reservations for this account across its connections. This check does not send or cancel orders.',
          )}
          onConfirm={async (beforeSend) => {
            await verifyProvider(target);
            beforeSend();
            await verify.mutateAsync({ name: target.name, revision: target.revision, beforeSend });
          }}
        >
          <Notice tone="warning">
            <p>{t(reconciliationEffect)}</p>
            <p>
              {t(
                'A fill or rejection can trigger an automatic halt. If orders must stay blocked, confirm a halt first.',
              )}
            </p>
          </Notice>
          {!access.hasToken && (
            <Button variant="outline" onClick={access.open}>
              <KeyRound aria-hidden />
              {t('Open Access')}
            </Button>
          )}
        </ConfirmDialog>
      )}
      {verify.data && !report && (
        <Notice tone="warning">
          {t(
            'This result belongs to an earlier connection or an unavailable snapshot. Check the account again.',
          )}
        </Notice>
      )}
      {report && (
        <div className="inset stack-sm">
          <div className="between" role="status">
            <strong>
              {resourceLabel(report.provider)} ·{' '}
              {t('Order records checked: {count}', { count: report.orders.length })}
            </strong>
            <span className="hint">
              {t('Checked at')} <Timestamp value={report.checked} />
            </span>
            <Status tone={report.unresolved ? 'warn' : 'ok'}>
              {t('Unresolved: {count}', { count: report.unresolved })}
            </Status>
          </div>
          <Records
            items={report.orders}
            label={t('Order records checked: {count}', { count: report.orders.length })}
            pageSize={10}
            empty={<p className="muted">{t('No orders to reconcile for this account.')}</p>}
            identify={(o) => o.clientOrderId}
            columns={[
              { title: t('Provider'), cell: (o) => resourceLabel(o.provider) },
              { title: t('Symbol'), cell: (o) => o.symbol },
              {
                title: t('Client order ID'),
                cell: (o) => <span className="mono">{o.clientOrderId}</span>,
              },
              {
                title: t('Status'),
                cell: (o) =>
                  o.issue ? (
                    <Status tone="warn">
                      {t(
                        (
                          {
                            lookup_unverified: 'Order status could not be verified',
                            account_unverified: 'Account identity changed or unavailable',
                            projection_unverified: 'Ledger update not confirmed',
                          } as const
                        )[o.issue],
                      )}
                    </Status>
                  ) : (
                    label(o.state)
                  ),
              },
            ]}
          />
        </div>
      )}
    </section>
  );
}
