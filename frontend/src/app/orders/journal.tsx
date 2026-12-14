'use client';
import { useState } from 'react';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useSearchParams } from 'next/navigation';
import { KeyRound, ListFilter, X } from 'lucide-react';
import { useAccess } from '@/components/access';
import { useLocale } from '@/components/providers/locale-provider';
import { Button } from '@/components/ui/button';
import { Field, SelectField } from '@/components/fields';
import {
  Heading,
  QueryNotice,
  Empty,
  Notice,
  Timestamp,
  Refresh,
  Digest,
  CopyButton,
} from '@/components/feedback';
import { Status } from '@/components/states';
import { Modal } from '@/components/modal';
import { Metadata } from '@/components/history';
import { ExecutionRows } from '@/components/execution-rows';
import { Records, Facts } from '@/components/records';
import { Pagination } from '@/components/pagination';
import { useOrderJournal, useFillJournal } from '@/lib/hooks/use-orders';
import { useRiskLimitsQuery } from '@/lib/hooks/use-risk';
import { instanceHref, connectionHref, shortHash, resourceLabel } from '@/lib/display';
import type { OrderRecord } from '@/lib/types';

const open = ['PENDING', 'ACK', 'PARTIAL'];
const phases = [...open, 'CANCELLED', 'EXPIRED', 'REJECTED', 'FILLED'];

function State({ state }: { state: string }) {
  const { label } = useLocale();
  return (
    <Status
      tone={
        state === 'REJECTED'
          ? 'alert'
          : state === 'PENDING'
            ? 'warn'
            : state === 'FILLED'
              ? 'ok'
              : open.includes(state)
                ? 'info'
                : 'neutral'
      }
    >
      {label(state)}
    </Status>
  );
}

function OrderFacts({ item }: { item: OrderRecord }) {
  const { t, label, amount } = useLocale();
  return (
    <div className="stack">
      <div className="between">
        <strong>
          {item.symbol} · {label(item.side)} · {label(item.type)}
        </strong>
        <State state={item.state} />
      </div>
      {item.state === 'PENDING' && (
        <Notice tone="warning">
          {t(
            'An unconfirmed order may have reached the venue. Check its status before taking another action. Never resubmit it as a retry.',
          )}
        </Notice>
      )}
      {item.retiredAt !== undefined && (
        <Notice>
          {t(
            'This order stays with its original definition. Late executions update exposure and history, but do not reach the replacement strategy.',
          )}
        </Notice>
      )}
      <div className="form-grid">
        <Facts
          rows={[
            [
              t('Original instance'),
              item.originId ? (
                item.retiredAt !== undefined ? (
                  resourceLabel(item.strategyInstance)
                ) : (
                  <Link
                    key="owner"
                    href={instanceHref(item.strategyInstance, { origin: item.originId })}
                  >
                    {resourceLabel(item.strategyInstance)}
                  </Link>
                )
              ) : (
                t('Unknown origin')
              ),
            ],
            [
              t('Origin ID'),
              item.originId ? (
                <CopyButton
                  key="owner-key"
                  value={item.originId}
                  label={t('Copy origin ID')}
                  display="code"
                />
              ) : undefined,
            ],
            [t('Original strategy'), item.strategy],
            [
              t('Revision'),
              item.strategyHash ? (
                <Digest key="revision" value={item.strategyHash} full />
              ) : undefined,
            ],
            ...(item.retiredAt !== undefined
              ? [
                  [t('Owner retired'), <Timestamp key="retired" value={item.retiredAt} />] as [
                    string,
                    React.ReactNode,
                  ],
                ]
              : []),
          ]}
        />
        <Facts
          rows={[
            [
              t('Provider'),
              <Link key="provider" href={connectionHref(item.provider)}>
                {resourceLabel(item.provider)}
              </Link>,
            ],
            [t('Quantity'), amount(item.quantity)],
            [t('Price'), amount(item.price)],
            [t('Submitted at'), <Timestamp value={item.placedAt} key="sent" />],
            [t('Acknowledged'), <Timestamp value={item.acknowledgedAt} key="ack" />],
            [t('Completed'), <Timestamp value={item.completedAt} key="done" />],
          ]}
        />
      </div>
      <Facts
        rows={[
          [
            t('Local order ID'),
            <CopyButton key="order" value={item.id} display="code" label={t('Copy order ID')} />,
          ],
          [t('Client ID'), <code key="client">{item.clientOrderId}</code>],
          [t('Venue ID'), item.externalReference],
        ]}
      />
      <Metadata data={item.metadata} />
    </div>
  );
}

function Inspector({
  id,
  close,
  select,
}: {
  id: string;
  close: () => void;
  select: (origin: string) => void;
}) {
  const { t } = useLocale();
  const [{ offset, limit }, page] = useState({ offset: 0, limit: 25 });
  const snapshot = useOrderJournal({ orderId: id, limit: 1, offset: 0 });
  const executions = useFillJournal(id, offset, limit);
  const item = snapshot.data?.orders[0];
  return (
    <Modal
      title={t('Order details')}
      size="wide"
      onClose={close}
      footer={(dismiss) => (
        <>
          {item?.originId && (
            <Button variant="outline" onClick={() => select(item.originId!)}>
              {t('Filter this origin')}
            </Button>
          )}
          <Button onClick={dismiss}>{t('Close')}</Button>
        </>
      )}
    >
      <div className="stack">
        <div className="between">
          <Refresh queries={[snapshot, executions]} maxAge={25000} />
          {item && open.includes(item.state) && (
            <Link href="/risk#reconcile">{t('Open order reconciliation')}</Link>
          )}
        </div>
        <QueryNotice query={snapshot} label={t('Order')} />
        {snapshot.data && !item && <Empty title={t('Order not found')} />}
        {item && <OrderFacts item={item} />}
        <h2>{t('Fill history')}</h2>
        <QueryNotice query={executions} label={t('Executions')} />
        <Pagination
          label={t('Fill history')}
          offset={offset}
          limit={limit}
          result={
            executions.data && {
              count: executions.data.executions.length,
              more: executions.data.more,
            }
          }
          onChange={(offset, limit) => page({ offset, limit })}
        >
          {executions.data && <ExecutionRows items={executions.data.executions} />}
        </Pagination>
      </div>
    </Modal>
  );
}

function journalSelection(params: URLSearchParams) {
  const phase = params.get('state') || 'open';
  const archived = params.get('archived') || 'false';
  const originId = params.get('origin')?.toLowerCase() || undefined;
  const order = params.get('order')?.toLowerCase() || undefined;
  const offset = params.get('offset') || '0';
  const limit = params.get('limit') || '25';
  const uuid = /^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/;
  if (
    ['state', 'archived', 'origin', 'order', 'offset', 'limit', 'q'].some(
      (key) => params.getAll(key).length > 1,
    ) ||
    !['open', 'all', ...phases].includes(phase) ||
    !['true', 'false'].includes(archived) ||
    (originId && !uuid.test(originId)) ||
    (order && !uuid.test(order)) ||
    !/^\d+$/.test(offset) ||
    Number(offset) > 2147483647 ||
    !/^\d+$/.test(limit) ||
    Number(limit) < 1 ||
    Number(limit) > 200
  )
    return;
  return {
    phase,
    archived: archived === 'true',
    originId,
    order,
    offset: Number(offset),
    limit: Number(limit),
    filter: params.get('q') ?? '',
  };
}

function JournalRows({
  selection,
}: {
  selection: NonNullable<ReturnType<typeof journalSelection>>;
}) {
  const { t, label, amount } = useLocale();
  const params = useSearchParams();
  const { originId, order, phase, archived, offset, limit, filter } = selection;
  const [search, edit] = useState(filter);
  const [applied, saveApplied] = useState(filter);
  if (applied !== filter) {
    saveApplied(filter);
    edit(filter);
  }
  function change(fields: Record<string, string | number | null>) {
    const p = new URLSearchParams(params);
    for (const [key, value] of Object.entries(fields)) {
      if (value === null || value === '') p.delete(key);
      else p.set(key, String(value));
    }
    window.history.replaceState(null, '', '/orders' + (p.size ? '?' + p : ''));
  }
  const query = useOrderJournal({
    q: filter || undefined,
    originId,
    archived,
    state: phase === 'open' ? open : phase === 'all' ? undefined : [phase],
    offset,
    limit,
  });
  return (
    <>
      <Heading
        title={t('Order journal')}
        subtitle={t('Gateway orders only. Local simulations have separate ledgers.')}
      >
        <Refresh queries={[query]} maxAge={25000} />
        <Button variant="outline" asChild>
          <Link href="/risk#reconcile">{t('Order reconciliation')}</Link>
        </Button>
      </Heading>
      <section className="sheet">
        <div className="inset stack">
          <form
            className="filter-row"
            onSubmit={(e) => {
              e.preventDefault();
              change({ q: search.trim(), offset: 0 });
            }}
          >
            <Field
              type="search"
              label={t('Search order IDs, instances, strategies or symbols')}
              value={search}
              onChange={(e) => edit(e.target.value)}
            />
            <SelectField
              label={t('Order state')}
              value={phase}
              onChange={(e) => change({ state: e.target.value, offset: 0 })}
            >
              <option value="open">{t('Open & unconfirmed')}</option>
              <option value="all">{t('All orders')}</option>
              {phases.map((v) => (
                <option value={v} key={v}>
                  {label(v)}
                </option>
              ))}
            </SelectField>
            <SelectField
              label={t('Origin status')}
              value={archived ? 'true' : 'all'}
              onChange={(e) =>
                change({ archived: e.target.value === 'true' ? 'true' : null, offset: 0 })
              }
            >
              <option value="all">{t('Active and archived')}</option>
              <option value="true">{t('Archived origins')}</option>
            </SelectField>
            <Button type="submit" variant="outline">
              <ListFilter aria-hidden />
              {t('Filter orders')}
            </Button>
          </form>
          {originId && (
            <div className="cluster">
              <span className="hint">{t('Origin ID')}</span>
              <code>{originId}</code>
              <Button variant="ghost" size="sm" onClick={() => change({ origin: null, offset: 0 })}>
                <X aria-hidden />
                {t('Clear origin filter')}
              </Button>
            </div>
          )}
          {(filter || archived || originId || phase !== 'open') && (
            <div className="cluster">
              {filter && <code>{filter}</code>}
              <Button
                variant="link"
                onClick={() => {
                  edit('');
                  change({ q: null, origin: null, offset: 0, state: null, archived: null });
                }}
              >
                {t('Clear filters')}
              </Button>
            </div>
          )}
          <QueryNotice query={query} label={t('Gateway orders')} />
        </div>
        <Pagination
          label={t('Gateway orders')}
          offset={offset}
          limit={limit}
          result={query.data && { count: query.data.orders.length, more: query.data.more }}
          onChange={(offset, limit) => change({ offset, limit })}
        >
          {query.data && (
            <Records
              label={t('Gateway orders')}
              items={query.data.orders}
              identify={(i) => i.id}
              empty={
                <Empty title={t('No gateway orders match these filters.')}>
                  {phase === 'open' && (
                    <>
                      <p>{t('Select all orders to include completed and rejected requests.')}</p>
                      <Button variant="outline" onClick={() => change({ state: 'all', offset: 0 })}>
                        {t('All orders')}
                      </Button>
                    </>
                  )}
                </Empty>
              }
              columns={[
                {
                  title: t('Order'),
                  width: '19%',
                  cell: (i) => (
                    <>
                      <Button variant="link" onClick={() => change({ order: i.id })}>
                        {i.symbol}
                      </Button>
                      <span className="hint block">
                        {resourceLabel(i.provider)} · {label(i.side)}
                      </span>
                    </>
                  ),
                },
                {
                  title: t('Origin'),
                  width: '23%',
                  cell: (i) => (
                    <>
                      <strong>{resourceLabel(i.strategyInstance) || t('Unknown origin')}</strong>
                      <span className="hint block">
                        {i.strategy}
                        {i.strategyHash ? ' · ' + shortHash(i.strategyHash) : ''}
                      </span>
                      {i.retiredAt !== undefined && (
                        <span className="hint block">{t('Archived definition')}</span>
                      )}
                    </>
                  ),
                },
                { title: t('State'), cell: (i) => <State state={i.state} /> },
                { title: t('Quantity'), numeric: true, cell: (i) => amount(i.quantity) },
                {
                  title: t('Price'),
                  numeric: true,
                  cell: (i) => (i.price ? amount(i.price) : label(i.type)),
                },
                { title: t('Submitted at'), cell: (i) => <Timestamp value={i.placedAt} /> },
              ]}
            />
          )}
        </Pagination>
      </section>
      {order && (
        <Inspector
          key={order}
          id={order}
          close={() => change({ order: null })}
          select={(origin) => {
            edit('');
            change({ origin, order: null, offset: 0, state: 'all', q: null });
          }}
        />
      )}
    </>
  );
}

export function Journal() {
  const { t } = useLocale();
  const access = useAccess();
  const params = useSearchParams();
  const risk = useRiskLimitsQuery(!access.hasToken);
  if (!access.hasToken)
    return (
      <div className="page-main">
        <Heading title={t('Order journal')} />
        <section className="sheet inset stack">
          <h2>{t('Gateway orders and executions')}</h2>
          <QueryNotice query={risk} label={t('Gateway')} />
          {risk.data && !risk.data.manualControl ? (
            <Notice tone="warning">
              {t('Configure gateway authentication to access the order journal.')}
            </Notice>
          ) : (
            <>
              <p className="muted">
                {t('Enter a gateway token to view orders across current and archived strategies.')}
              </p>
              <div>
                <Button onClick={access.open}>
                  <KeyRound aria-hidden />
                  {t('Open Access')}
                </Button>
              </div>
            </>
          )}
        </section>
      </div>
    );
  const selection = journalSelection(params);
  return (
    <div className="page-main">
      {selection ? (
        <JournalRows key={access.revision} selection={selection} />
      ) : (
        <>
          <Heading title={t('Order journal')} />
          <Notice title={t('Invalid order journal link')} tone="warning" announce>
            <p>{t('Check the order state, origin, order ID and page size. No search was run.')}</p>
            <Link href="/orders?state=all">{t('Open unfiltered journal')}</Link>
          </Notice>
        </>
      )}
    </div>
  );
}
