'use client';
import { resourceLabel } from '@/lib/display';
import { useState, useRef, useLayoutEffect } from 'react';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useLocale } from '@/components/providers/locale-provider';
import { Digest, Empty, Notice, Timestamp } from '@/components/feedback';
import { Filters, SelectField } from '@/components/fields';
import { eventIndex } from '@/components/timeline/projection';
import { Button } from '@/components/ui/button';
import { Modal } from '@/components/modal';
import { Facts, Records } from '@/components/records';
import {
  archiveHref,
  feedName,
  priceUnit,
  seriesRange,
  sizeUnit,
  simulationEventName,
} from '@/lib/markets';
import type {
  SimulationReport,
  SimulationBalance,
  SimulationOrder,
  SimulationMovement,
} from '@/lib/types';
import { CancelPaper } from './paper';

type Props = { report: SimulationReport };
export function Orders({
  report: r,
  canCancel,
  review,
  checking,
}: Props & { canCancel: boolean; review: boolean; checking: boolean }) {
  const ui = useLocale();
  const { t, amount, label } = ui;
  const [search, edit] = useState('');
  const [filter, setFilter] = useState('');
  const [inspecting, inspect] = useState<string>();
  const heading = useRef<HTMLHeadingElement>(null);
  useLayoutEffect(() => {
    if (review) heading.current?.focus();
  }, [review]);
  const states = new Set<string>(r.result.orders.map((o) => o.state));
  // A polling update can move the last matching order into another
  // state. The visible filter must continue to match the row predicate.
  if (filter && filter !== 'open') states.add(filter);
  const rows = r.result.orders.filter(
    (o) =>
      (!filter || (filter === 'open' ? !o.completed : o.state === filter)) &&
      o.id.includes(search.trim()),
  );
  // Sandbox orders are appended in submission order. Begin an explicit
  // review with the newest rows, even if the previous page was filtered.
  if (review) rows.reverse();
  const shown = r.result.orders.find((o) => o.id === inspecting);
  const size = sizeUnit(r.instrument, ui) ?? t('Not reported');
  const unit = priceUnit(r.instrument) ?? t('Not reported');
  return (
    <section className="sheet">
      <div className="stack inset">
        <h2 tabIndex={-1} ref={heading}>
          {t('Simulated orders')}
        </h2>
        {checking && <p role="status">{t('Checking orders. Showing the previous snapshot.')}</p>}
        {review && (
          <p className="hint">
            {t('Newest submissions first. A pending order may not appear yet.')}
          </p>
        )}
        <Filters label={t('Order ID')} search={search} change={edit}>
          <SelectField
            label={t('State')}
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
          >
            <option value="">{t('All states')}</option>
            <option value="open">{t('Working orders')}</option>
            {Array.from(states).map((s) => (
              <option key={s} value={s}>
                {label(s)}
              </option>
            ))}
          </SelectField>
        </Filters>
      </div>
      <Records
        items={rows}
        label={t('Simulated orders')}
        identify={(o) => o.id}
        pageSize={25}
        dense
        empty={<Empty title={t('No matching simulated orders.')} />}
        columns={[
          {
            title: t('Order ID'),
            width: '19%',
            cell: (o) => (
              <>
                <Button variant="link" onClick={() => inspect(o.id)}>
                  {o.id}
                </Button>
                <div className="hint">
                  {label(o.side)} · {label(o.type)} · {o.tif}
                </div>
              </>
            ),
            sort: (o) => o.id,
          },
          {
            title: t('State'),
            width: '18%',
            cell: (o) => (
              <>
                {label(o.state)}
                <span className="hint block">{o.reason && label(o.reason)}</span>
              </>
            ),
            sort: (o) => o.state,
          },
          { title: t('Quantity') + ' · ' + size, cell: (o) => amount(o.quantity), numeric: true },
          { title: t('Filled') + ' · ' + size, cell: (o) => amount(o.filled), numeric: true },
          { title: t('Average') + ' · ' + unit, cell: (o) => amount(o.average), numeric: true },
          {
            title: t('Submitted at'),
            width: '22%',
            cell: (o) => <Timestamp value={o.sent} />,
            sort: (o) => o.sent,
          },
        ]}
      />
      {shown && (
        <OrderSheet
          report={r}
          order={shown}
          canCancel={canCancel}
          close={() => inspect(undefined)}
        />
      )}
    </section>
  );
}

function OrderSheet({
  report: r,
  order: o,
  canCancel,
  close,
}: Props & { order: SimulationOrder; canCancel: boolean; close: () => void }) {
  const { amount, label, t } = useLocale();
  const active = !r.header.finished && r.header.mode === 'paper';
  return (
    <Modal
      title={o.id}
      description={r.header.key}
      onClose={close}
      footer={active && !o.completed && <CancelPaper report={r} order={o} enabled={canCancel} />}
    >
      <div className="stack">
        <Facts
          rows={[
            [t('State'), label(o.state)],
            [t('Reason'), o.reason && label(o.reason)],
            [t('Side'), label(o.side)],
            [t('Order type'), label(o.type)],
            [t('Time in force'), o.tif],
            [t('Quantity'), amount(o.quantity)],
            [t('Limit price'), amount(o.price)],
            [t('Filled'), amount(o.filled)],
            [t('Average'), amount(o.average)],
            [t('Submitted at'), <Timestamp key="sent" value={o.sent} />],
            [t('Due'), <Timestamp key="due" value={o.due} />],
            [t('Accepted'), <Timestamp key="accept" value={o.accepted} />],
            [t('Cancellation due'), <Timestamp key="cancel" value={o.cancelAt} />],
            [t('Local expiry · UTC'), <Timestamp key="timer" value={o.expireAt} />],
            [t('Completed'), <Timestamp key="complete" value={o.completed} />],
          ]}
        />
        <Fills report={r} order={o.id} />
      </div>
    </Modal>
  );
}

export function Fills({
  report: r,
  order,
  search = '',
  onSearch,
  onLocate,
}: Props & {
  order?: string;
  search?: string;
  onSearch?: (value: string) => void;
  onLocate?: (id: string) => void;
}) {
  const ui = useLocale();
  const { t, label, amount } = ui;
  function plotted(time: number, sequence: string) {
    return eventIndex(r.result.curve, { time, sequence, kind: 'market' }) !== undefined;
  }
  const rows = r.result.fills.filter((f) =>
    order
      ? f.orderId === order
      : [f.id, f.orderId, f.sequence].some((id) => id.includes(search.trim())),
  );
  return (
    <section className="sheet">
      <div className="stack inset">
        <h2>{t('Simulated fills')}</h2>
        {onSearch && (
          <Filters label={t('Order, fill ID or sequence')} search={search} change={onSearch} />
        )}
      </div>
      <Records
        items={rows}
        label={t('Simulated fills')}
        identify={(f) => f.id}
        pageSize={25}
        dense
        empty={<Empty title={t('No matching fills.')} />}
        columns={[
          {
            title: t('Fill'),
            width: '20%',
            cell: (f) => (
              <>
                {onLocate && plotted(f.time, f.sequence) ? (
                  <Button
                    variant="link"
                    aria-label={t('Show {id} on chart', { id: f.id })}
                    onClick={() => onLocate(f.id)}
                  >
                    <code>{f.id}</code>
                  </Button>
                ) : (
                  <code>{f.id}</code>
                )}
                <span className="hint block">{f.orderId}</span>
                {label(f.side)} · {label(f.liquidity)}
              </>
            ),
            sort: (f) => f.id,
          },
          {
            title: t('Event time'),
            width: '22%',
            cell: (f) => (
              <>
                <Timestamp value={f.time} />
                <code className="hint block">{f.sequence}</code>
              </>
            ),
            sort: (f) => f.time,
          },
          {
            title: t('Price') + ' · ' + (priceUnit(r.instrument) ?? t('Not reported')),
            numeric: true,
            cell: (f) => amount(f.price),
          },
          {
            title: t('Quantity') + ' · ' + (sizeUnit(r.instrument, ui) ?? t('Not reported')),
            numeric: true,
            cell: (f) => amount(f.quantity),
          },
          {
            title: t('Fee'),
            numeric: true,
            cell: (f) => (
              <>
                {amount(f.fee)} {f.feeAsset}
              </>
            ),
          },
        ]}
      />
    </section>
  );
}
function Balance({ report: r, balance: b }: Props & { balance: SimulationBalance }) {
  const ui = useLocale();
  const { t, amount } = ui;
  const cash = (v: string) => amount(v) + ' ' + r.header.currency;
  const valued = r.header.observations > 0;
  const units = (v: string) =>
    amount(v) + ' ' + (sizeUnit(r.instrument, ui, v) ?? t('Not reported'));
  return (
    <div className="balance-values stack-sm">
      {r.instrument.model === 'future' && b.free.startsWith('-') && (
        <Notice tone="warning" title={t('Collateral shortfall')}>
          {t(
            'Equity is below initial margin plus order holds. Negative availability is not credit.',
          )}
        </Notice>
      )}
      <Facts
        rows={[
          [t('Equity'), valued ? cash(b.equity) : undefined],
          [t('Cash'), cash(b.cash)],
          [t('Available'), cash(b.free)],
          [t('Frozen'), cash(b.frozen)],
          [t('Position'), units(b.position)],
          [t('Units held'), units(b.heldUnits)],
          [
            t('Entry price'),
            valued && Number(b.position) !== 0
              ? amount(b.entry) + ' ' + (priceUnit(r.instrument) ?? '')
              : undefined,
          ],
          [t('Margin'), cash(b.margin)],
          [t('Maintenance margin'), cash(b.maintenance)],
          [t('Net P&L'), valued ? cash(b.pnl) : undefined],
          [t('Realized P&L'), valued ? cash(b.realized) : undefined],
          [t('Unrealized P&L'), valued ? cash(b.unrealized) : undefined],
          [t('Cumulative fees'), cash(b.fees)],
          [t('Net funding'), cash(b.funding)],
        ]}
      />
    </div>
  );
}

export function Account({ report: r }: Props) {
  const ui = useLocale();
  const { t, label, amount } = ui;
  const [selected, inspect] = useState<SimulationMovement>();
  const indexed = r.result.account.map((move, index) => ({ move, index }));
  return (
    <div className="stack">
      <section className="sheet inset stack-sm">
        <h2>{t('Virtual account')}</h2>
        <p className="hint">
          {t('Initial equity')}:{' '}
          {r.header.observations
            ? amount(r.result.initialEquity) + ' ' + r.header.currency
            : t(
                r.header.finished || r.header.state === 'saving' || r.header.state === 'settling'
                  ? 'Not reported'
                  : 'Waiting for the first valuation.',
              )}
          {r.header.observations > 0 && (
            <>
              {' '}
              · {t('Max drawdown')}: {amount(r.header.maxDrawdownPct)}%
            </>
          )}
        </p>
        <Balance report={r} balance={r.result.balance} />
      </section>
      <section className="sheet movement-list">
        <div className="stack-sm inset">
          <h2>
            {t('Account ledger')} · {r.header.currency}
          </h2>
          <p className="hint">
            {t('Each row shows the balance after that transition. Fees are valued at execution.')}
          </p>
        </div>
        <Records
          items={indexed}
          label={t('Account ledger')}
          identify={(r) => String(r.index)}
          pageSize={25}
          dense
          empty={<Empty title={t('No account movements.')} />}
          columns={[
            {
              title: t('Event'),
              cell: ({ move: m }) => (
                <>
                  <Button variant="link" onClick={() => inspect(m)}>
                    {simulationEventName(m.kind, ui)}
                  </Button>
                  <span className="hint block">{m.orderId ?? m.fillId}</span>
                </>
              ),
            },
            {
              title: t('Event time'),
              cell: ({ move: m }) => <Timestamp value={m.time} />,
              width: '23%',
            },
            { title: t('Available'), numeric: true, cell: ({ move: m }) => amount(m.balance.free) },
            { title: t('Frozen'), numeric: true, cell: ({ move: m }) => amount(m.balance.frozen) },
            { title: t('Equity'), numeric: true, cell: ({ move: m }) => amount(m.balance.equity) },
            { title: t('Net P&L'), numeric: true, cell: ({ move: m }) => amount(m.balance.pnl) },
          ]}
        />
        {selected && (
          <Modal
            title={simulationEventName(selected.kind, ui)}
            description={r.header.key}
            onClose={() => inspect(undefined)}
          >
            <div className="stack">
              <Timestamp value={selected.time} />
              {(selected.orderId || selected.fillId) && (
                <div className="cluster">
                  {selected.orderId && <code>{selected.orderId}</code>}
                  {selected.fillId && <code>{selected.fillId}</code>}
                </div>
              )}
              {selected.reason && <p>{label(selected.reason)}</p>}
              {selected.amount && (
                <p>
                  {t('Amount')}: {amount(selected.amount)} {r.header.currency}
                </p>
              )}
              <Balance report={r} balance={selected.balance} />
            </div>
          </Modal>
        )}
      </section>
    </div>
  );
}

export function Trace({ report: r }: Props) {
  const ui = useLocale();
  const { t, amount } = ui;
  const h = r.header;
  const { key, feed, first, last } = h;
  const archive =
    h.mode === 'paper' && first && last
      ? seriesRange({ key, feed, first, last, count: h.observations })
      : r.request.window;
  return (
    <div className="stack">
      <section className="sheet inset stack">
        <h2>{t('Run inputs')}</h2>
        <Facts
          rows={[
            [t('Run ID'), <code key="id">{h.id}</code>],
            [t('Model'), r.modelVersion],
            [t('Script contract'), String(r.request.contract ?? 1)],
            [t('Strategy'), resourceLabel(h.strategy) + ' · ' + resourceLabel(h.tag)],
            [t('Revision hash'), <Digest key="version" value={h.hash} full />],
            [t('Input fingerprint'), <Digest key="input" value={r.inputHash} full />],
            [t('Instrument'), h.key],
            [t('Feed'), feedName(h.feed, ui)],
            [
              t(h.feed === '1m' ? 'First bar close' : 'First public trade'),
              <Timestamp key="first" value={h.first} />,
            ],
            [
              t(h.feed === '1m' ? 'Latest bar close' : 'Latest public trade'),
              <Timestamp key="last" value={h.last} />,
            ],
            [t('Latest valuation'), <Timestamp key="valued" value={r.result.curve.at(-1)?.time} />],
            [t('Started'), <Timestamp key="start" value={h.started} />],
            [t('Completed'), <Timestamp key="end" value={h.finished} />],
          ]}
        />
        <Link href={archiveHref(archive)}>{t('Open archive')}</Link>
        <details>
          <summary>{t('Simulation inputs')}</summary>
          <pre>{JSON.stringify(r.request, null, 2)}</pre>
        </details>
        <details>
          <summary>{t('Contract terms')}</summary>
          <pre>{JSON.stringify(r.instrument, null, 2)}</pre>
        </details>
        <p className="hint">
          {t(
            'The input fingerprint covers consumed events and references, not receipt time. Compare the strategy hash, scenario and model version separately.',
          )}
        </p>
      </section>
      {r.references.length > 0 && (
        <section className="sheet">
          <h2 className="inset">{t('Reference data')}</h2>
          <Records
            label={t('Reference data')}
            items={r.references}
            identify={(i) => JSON.stringify([i.time, i.sequence, i.origin])}
            pageSize={10}
            columns={[
              { title: t('Exchange time'), cell: (i) => <Timestamp value={i.time} /> },
              { title: t('Source'), cell: (i) => <code>{i.origin}</code> },
              {
                title: r.instrument.feeds.includes('funding')
                  ? t('Funding rate (fraction)')
                  : t('Settlement index') + ' · ' + (r.instrument.quote ?? t('Not reported')),
                cell: (i) => amount(i.price),
                numeric: true,
              },
              { title: t('Sequence'), cell: (i) => <code>{i.sequence}</code> },
            ]}
          />
        </section>
      )}
      <section className="sheet inset stack">
        <h2>{t('Strategy logs')}</h2>
        <p className="hint">
          {t('Showing {count} of {total} raw messages.', {
            count: r.logs.length,
            total: r.logCount,
          })}
        </p>
        {r.logs.length ? <pre>{r.logs.join('\n')}</pre> : <p>{t('No strategy logs.')}</p>}
      </section>
    </div>
  );
}
