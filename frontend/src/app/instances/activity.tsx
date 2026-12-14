'use client';
import { resourceLabel } from '@/lib/display';
import { ExecutionRows } from '@/components/execution-rows';
import { useLocale } from '@/components/providers/locale-provider';

import { useState } from 'react';
import {
  useInstanceBalancesQuery,
  useInstanceExecutionsQuery,
  useInstanceOrdersQuery,
} from '@/lib/hooks/use-instances';
import { Field, SelectField } from '@/components/fields';
import { Button } from '@/components/ui/button';
import { Empty, QueryNotice, Refresh, Timestamp } from '@/components/feedback';
import { Facts, Records } from '@/components/records';
import { Balances, Metadata } from '@/components/history';

type Props = { id: string; originId: string; providers: string[] };
function ProviderSelect({
  providers,
  value,
  select,
}: {
  providers: string[];
  value: string;
  select: (value: string) => void;
}) {
  const { t } = useLocale();

  return (
    <SelectField
      label={t('Provider')}
      value={value}
      onChange={(event) => select(event.target.value)}
    >
      <option value="">{t('All providers')}</option>
      {providers.map((name) => (
        <option key={name} value={name}>
          {resourceLabel(name)}
        </option>
      ))}
    </SelectField>
  );
}

export function Orders({
  id,
  originId,
  providers,
  inspect,
}: { inspect: (order: string) => void } & Props) {
  const { t, amount, label } = useLocale();

  const [provider, select] = useState('');
  const [filter, setFilter] = useState('');
  const query = useInstanceOrdersQuery(id, { originId, limit: 100, provider });
  const items = query.data?.orders.filter((entry) =>
    [
      entry.id,
      entry.clientOrderId,
      entry.state,
      label(entry.state),
      entry.symbol,
      entry.externalReference,
    ].some((value) => value?.toUpperCase().includes(filter.trim().toUpperCase())),
  );
  return (
    <section className="stack">
      <div className="between">
        <h2>{t('Recent orders')}</h2>
        <Refresh queries={[query]} label={t('Refresh orders')} />
      </div>
      <div className="filter-row">
        <Field
          label={t('Order, state or symbol')}
          type="search"
          value={filter}
          onChange={(event) => setFilter(event.target.value)}
        />
        <ProviderSelect providers={providers} value={provider} select={select} />
      </div>
      <QueryNotice query={query} label={t('Orders')} />
      {items && (
        <>
          <p className="hint" role="status">
            {t('Matches: {matches} · Recent orders: {total} (up to 100)', {
              matches: items.length,
              total: query.data!.count,
            })}
          </p>
          <Records
            key={provider + ':' + filter}
            label={t('Orders')}
            items={items}
            identify={(item) => item.id}
            pageSize={25}
            empty={
              <Empty title={t('No matching orders')}>
                <p>{t('Dry runs log order intent only.')}</p>
              </Empty>
            }
            columns={[
              {
                title: t('Market'),
                sort: (item) => item.symbol,
                cell: (item) => (
                  <>
                    {item.symbol}
                    <span className="hint block">{resourceLabel(item.provider)}</span>
                  </>
                ),
              },
              {
                title: t('Order'),
                cell: (item) => (
                  <>
                    {label(item.side)} ·{' '}
                    {item.type.toLowerCase() === 'limit'
                      ? t('Limit order')
                      : item.type.toLowerCase() === 'market'
                        ? t('Market order')
                        : item.type}
                    <span className="mono block">{label(item.state)}</span>
                  </>
                ),
              },
              { title: t('Quantity'), numeric: true, cell: (item) => amount(item.quantity) },
              { title: t('Order price'), numeric: true, cell: (item) => amount(item.price) },
              {
                title: t('Placed'),
                sort: (item) => item.placedAt,
                cell: (item) => <Timestamp value={item.placedAt} />,
              },
              {
                title: t('Record'),
                cell: (item) => (
                  <>
                    <details>
                      <summary>{t('Order details')}</summary>
                      <Facts
                        rows={[
                          [t('Order ID'), item.id],
                          [t('Client ID'), item.clientOrderId],
                          [t('Venue ID'), item.externalReference],
                          [t('Acknowledged'), <Timestamp key="ack" value={item.acknowledgedAt} />],
                          [t('Completed'), <Timestamp key="finish" value={item.completedAt} />],
                          [t('Created'), <Timestamp key="created" value={item.createdAt} />],
                          [t('Updated'), <Timestamp key="updated" value={item.updatedAt} />],
                        ]}
                      />
                      <Metadata data={item.metadata} />
                    </details>
                    <Button variant="link" onClick={() => inspect(item.id)}>
                      {t('View fills')}
                    </Button>
                  </>
                ),
              },
            ]}
          />
        </>
      )}
    </section>
  );
}

export function Executions({
  id,
  originId,
  providers,
  orderId,
  clear,
}: { orderId?: string; clear: () => void } & Props) {
  const { t } = useLocale();

  const [provider, select] = useState('');
  const query = useInstanceExecutionsQuery(id, { originId, limit: 100, provider, orderId });
  return (
    <section className="stack">
      <div className="between">
        <h2>{t('Recent executions')}</h2>
        <Refresh queries={[query]} label={t('Refresh executions')} />
      </div>
      <div className="filter-row">
        <ProviderSelect providers={providers} value={provider} select={select} />
        {orderId && (
          <div className="cluster">
            <code>{orderId}</code>
            <Button variant="link" onClick={clear}>
              {t('Clear order filter')}
            </Button>
          </div>
        )}
      </div>
      <QueryNotice query={query} label={t('Executions')} />
      {query.data && (
        <>
          <p className="hint">
            {t('{count} executions · Up to 100 records', { count: query.data.count })}
          </p>
          <ExecutionRows key={provider + ':' + orderId} items={query.data.executions} localPages />
        </>
      )}
    </section>
  );
}

export function AccountBalances({ providers }: Pick<Props, 'providers'>) {
  const { t } = useLocale();

  const query = useInstanceBalancesQuery(providers, 50, true);
  return (
    <section className="stack">
      <div className="between">
        <h2>{t('Provider balances')}</h2>
        <Refresh queries={[query]} label={t('Refresh balances')} />
      </div>
      <p className="hint">
        {t(
          'Latest 50 records per provider. Account balances are shared across strategies, not allocated to this instance.',
        )}
      </p>
      <p className="hint">
        {t(
          'Records follow the connection name, including any previous account. They are not current buying power.',
        )}
      </p>
      <QueryNotice query={query} label={t('Provider balances')} />
      {query.data && (
        <>
          {query.data.unavailable?.length > 0 && (
            <p className="warning" role="alert">
              {t('Missing providers:')} {query.data.unavailable.map(resourceLabel).join(', ')}
            </p>
          )}
          <Balances items={query.data.balances} />
        </>
      )}
    </section>
  );
}
