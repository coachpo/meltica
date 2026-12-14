'use client';
import { useState } from 'react';
import { useSearchParams } from 'next/navigation';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { KeyRound } from 'lucide-react';
import { useLocale } from '@/components/providers/locale-provider';
import { useContextHold } from '@/components/context-status';
import { useAccess } from '@/components/access';
import { Heading, QueryNotice, Refresh, Notice } from '@/components/feedback';
import { Button } from '@/components/ui/button';
import { useTransferStatus, useTransferInbox } from '@/lib/hooks/use-transfers';
import { useProvidersQuery } from '@/lib/hooks/use-providers';
import { RequestID } from './details';
import { resourceLabel } from '@/lib/display';
import { outstanding, type TransferAttempt } from '@/lib/transfer-evidence';
import { Prepare, type Reviewed } from './prepare';
import { Confirmation } from './confirmation';
import { Journal, Receipt } from './journal';

function Workspace({ enabled, initial }: { enabled: boolean; initial: string }) {
  const { t } = useLocale();
  const [selected, select] = useState(initial);
  const [review, approve] = useState<Reviewed>();
  const inbox = useTransferInbox();
  const last = inbox?.last;
  const [active, open] = useState<TransferAttempt>();
  const request = active && (inbox?.entries[active.id] ?? active);
  const previous = Object.values(inbox?.entries ?? {})
    .filter(
      (item) =>
        item.terms &&
        item.id !== last?.id &&
        (item.conflict || !item.result || outstanding(item.result)),
    )
    .reverse();
  const providers = useProvidersQuery(enabled);
  const current = providers.data?.rows.find((p) => p.name === selected);
  const blocked =
    !enabled ||
    !!providers.error ||
    providers.fetchStatus === 'paused' ||
    !current?.credentialsConfigured ||
    current.revision !== review?.revision ||
    selected !== review?.value.provider;
  return (
    <>
      {last && (
        <Notice
          tone={
            last.conflict || last.pending || !last.result || outstanding(last.result)
              ? 'warning'
              : 'info'
          }
          title={t('Last request in this tab')}
        >
          <div className="cluster">
            <RequestID id={last.id} />
            <Button variant="link" onClick={() => open(last)}>
              {t('View result')}
            </Button>
          </div>
          {last.pending && (
            <p role="status">{t('Waiting for the gateway. Do not send another transfer.')}</p>
          )}
          {!!last.failure && !last.result && (
            <p>{t('Check the original request before taking another action.')}</p>
          )}
        </Notice>
      )}
      {!!previous.length && (
        <section className="sheet inset stack-sm">
          <h2>{t('Other unresolved requests in this tab')}</h2>
          <ul className="divide">
            {previous.map((item) => (
              <li key={item.id} className="between">
                <span>
                  {resourceLabel(item.terms!.provider)} · {item.terms!.asset}
                </span>
                <Button
                  variant="link"
                  aria-label={t('Review request {id}', { id: item.id })}
                  onClick={() => open(item)}
                >
                  <code>{item.id}</code>
                </Button>
              </li>
            ))}
          </ul>
        </section>
      )}
      {enabled && (
        <div className="split">
          <Prepare key={last?.id} provider={selected} change={select} review={approve} />
          <aside className="sheet inset stack-sm">
            <h2>{t('Before moving funds')}</h2>
            <p>
              {t(
                'This moves actual funds within one exchange account, even if your strategies use dry run mode.',
              )}
            </p>
            <p>
              {t(
                'Choose a direct route and check the available amount. A transfer requires separate confirmation and never starts automatically.',
              )}
            </p>
            <p>
              {t(
                'Unconfirmed orders or debits can block new transfers from the same source wallet and asset.',
              )}
            </p>
            <Link href="/orders">{t('Order journal')}</Link>
          </aside>
        </div>
      )}
      <Journal provider={selected} open={open} />
      {review && (
        <Confirmation
          key={review.value.id}
          value={review.value}
          blocked={blocked}
          close={() => approve(undefined)}
          complete={(id) => {
            approve(undefined);
            open({ id });
          }}
        />
      )}
      {request && (
        <Receipt key={request.id} value={request} enabled={enabled} close={() => open(undefined)} />
      )}
    </>
  );
}

export function Transfers() {
  const { t } = useLocale();
  const access = useAccess();
  const params = useSearchParams();
  const status = useTransferStatus();
  const read = status.data?.history ?? false;
  const provider = params.get('provider') ?? '';
  const uncertain = useContextHold();
  const enabled =
    !uncertain && !!status.data?.enabled && !status.error && status.fetchStatus !== 'paused';
  return (
    <div className="page-main">
      <Heading
        title={t('Transfers')}
        subtitle={t(
          'Move funds between supported wallets on the same exchange account or verify an earlier request.',
        )}
      >
        <Refresh queries={[status]} />
      </Heading>
      <QueryNotice query={status} label={t('Transfer availability')} />
      {status.data && !enabled && (
        <Notice tone="warning" title={t('Manual transfers unavailable')}>
          <p>
            {t(
              read
                ? 'Transfers and signed account checks are disabled. The local journal is still available with a gateway token.'
                : 'This gateway does not provide authenticated access to transfers or their history.',
            )}
          </p>
        </Notice>
      )}
      {read && !access.hasToken && (
        <section className="sheet inset stack">
          <h2>{t('Gateway access')}</h2>
          <p>
            {t(
              'Enter your gateway token to view private transfer history. Do not enter exchange credentials here.',
            )}
          </p>
          <div>
            <Button onClick={access.open}>
              <KeyRound aria-hidden />
              {t('Open Access')}
            </Button>
          </div>
        </section>
      )}
      {read && access.hasToken && (
        <Workspace
          key={JSON.stringify([access.revision, provider])}
          enabled={enabled}
          initial={provider}
        />
      )}
    </div>
  );
}
