'use client';
import { resourceLabel } from '@/lib/display';
import { useLocale } from '@/components/providers/locale-provider';
import { InstanceState, Status, TradingMode } from '@/components/states';
import { CopyButton, Timestamp } from '@/components/feedback';
import { Records, Facts } from '@/components/records';
import { venueName } from '@/lib/markets';
import type { TransferProfile, TransferDependency, TransferRecord } from '@/lib/types';
import { wallet } from '@/lib/wallet';
import { mode } from './terms';
import type { TransferTerms } from '@/lib/transfer-evidence';

function Grant({ value }: { value: TransferProfile['transferPermission'] }) {
  const { t } = useLocale();
  const grants = {
    granted: 'Granted',
    denied: 'Denied',
    conditional: 'Conditional',
    unknown: 'Unknown',
  } as const;
  return (
    <Status
      tone={
        value === 'denied'
          ? 'alert'
          : value === 'granted'
            ? 'ok'
            : value === 'conditional'
              ? 'warn'
              : 'neutral'
      }
    >
      {t(grants[value])}
    </Status>
  );
}

export function State({ value }: { value: TransferRecord['state'] }) {
  const { t } = useLocale();
  const states = {
    succeeded: 'Succeeded',
    failed: 'Failed',
    pending: 'Pending',
    unknown: 'Unconfirmed',
  } as const;
  return (
    <Status tone={value === 'succeeded' ? 'ok' : value === 'failed' ? 'alert' : 'warn'}>
      {t(states[value])}
    </Status>
  );
}

export function Identity({ profile: p }: { profile: TransferProfile }) {
  const ui = useLocale();
  const { t } = ui;
  return (
    <div className="stack-sm">
      <h3>{t('Inspected account')}</h3>
      <Facts
        rows={[
          [t('Exchange'), venueName(p.venue)],
          [t('Provider'), resourceLabel(p.provider)],
          [t('Account reference'), <code key="a">{p.account}</code>],
          [t('Account mode'), mode(p.mode, ui)],
          [t('Spot trading access'), <Grant key="spot" value={p.spotPermission} />],
          [t('Internal transfer access'), <Grant key="transfer" value={p.transferPermission} />],
        ]}
      />
      <p className="hint">
        {t(
          'Public quotes say nothing about these permissions. Conditional access still depends on the exchange and the selected asset.',
        )}
      </p>
      <p className="hint">
        {t(
          p.venue === 'okx'
            ? 'Spot and derivatives share the trading account. There is no separate transfer between them.'
            : p.mode === 'portfolio'
              ? 'Use the portfolio margin wallet for eligible positions. Separate derivatives wallets are unavailable.'
              : p.mode === 'separate'
                ? 'Separate balances may require a transfer before trading. Only verified direct routes are selectable.'
                : 'Only routes reported for this account are available. No intermediate transfers are made.',
        )}
      </p>
      <details>
        <summary>{t('Supported and unavailable routes')}</summary>
        {p.wallets.length > 0 && (
          <Records
            dense
            items={p.wallets}
            identify={(v) => v}
            label={t('Wallet routes')}
            columns={[
              { title: t('Source wallet'), cell: (v) => wallet(v, ui) },
              {
                title: t('Direct destinations'),
                cell: (v) =>
                  p.routes
                    .filter((x) => x.from === v)
                    .map((x) => wallet(x.to, ui))
                    .join(' · ') || t('None'),
              },
              {
                title: t('Unavailable destinations'),
                cell: (v) =>
                  p.wallets
                    .filter((d) => d !== v && !p.routes.some((x) => x.from === v && x.to === d))
                    .map((d) => wallet(d, ui))
                    .join(' · ') || t('None'),
              },
            ]}
          />
        )}
        <p className="hint">
          {t(
            'Unlisted routes, sub-accounts, withdrawals and transfers between exchanges are not supported.',
          )}
        </p>
      </details>
    </div>
  );
}

export function Dependencies({ items }: { items: TransferDependency[] }) {
  const { t } = useLocale();
  return (
    <div className="stack-sm">
      <h3>{t('Affected strategy instances')}</h3>
      <p className="hint">
        {t(
          'Includes local providers using this API key. Other keys and external clients are not visible.',
        )}
      </p>
      <Records
        dense
        items={items}
        identify={(i) => JSON.stringify([i.provider, i.id])}
        label={t('Known dependencies')}
        pageSize={10}
        empty={<p className="hint">{t('No known local dependencies.')}</p>}
        columns={[
          {
            title: t('Instance'),
            cell: (i) => (
              <>
                <strong>{resourceLabel(i.id)}</strong>
                <span className="hint block">{resourceLabel(i.provider)}</span>
                <code className="hint block">
                  {t('Origin ID')}: {i.originId}
                </code>
              </>
            ),
          },
          { title: t('State'), cell: (i) => <InstanceState running={i.running} /> },
          { title: t('Trading mode'), cell: (i) => <TradingMode dryRun={i.dryRun} /> },
        ]}
      />
    </div>
  );
}
export function RequestID({ id }: { id: string }) {
  const { t } = useLocale();
  return <CopyButton display="code" value={id} label={t('Copy request ID')} />;
}

export function Terms({ row: r }: { row: TransferTerms }) {
  const ui = useLocale();
  const { t, amount } = ui;
  return (
    <div className="stack">
      <div className="sheet inset stack-sm">
        <h3 className="mono">
          {amount(r.amount)} {r.asset}
        </h3>
        <p>
          <strong>
            {wallet(r.from, ui)} → {wallet(r.to, ui)}
          </strong>
        </p>
        <div>
          {venueName(r.venue)} · {resourceLabel(r.provider)} · <code>{r.account}</code>
        </div>
      </div>
      <Facts
        rows={[
          [t('Request ID'), <RequestID key="id" id={r.id} />],
          [t('Account mode'), mode(r.mode, ui)],
          [
            t('Available at review'),
            <span className="mono" key="amt">
              {amount(r.available)} {r.asset}
            </span>,
          ],
          [t('Balance field'), <code key="basis">{r.basis}</code>],
          [t('Balance checked'), <Timestamp key="at" value={r.checked} />],
        ]}
      />
      <Dependencies items={r.dependents} />
    </div>
  );
}
