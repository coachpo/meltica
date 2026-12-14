'use client';
import { resourceLabel } from '@/lib/display';
import { useLocale } from '@/components/providers/locale-provider';

import { useState } from 'react';
import type { BalanceRecord } from '@/lib/types';
import { redactSettings } from '@/lib/settings';
import { useProviderBalancesQuery } from '@/lib/hooks/use-providers';
import { Field, SelectField } from './fields';
import { Button } from './ui/button';
import { Empty, QueryNotice, Refresh, Timestamp } from './feedback';
import { Records } from './records';

export function Metadata({ data }: { data?: Record<string, unknown> }) {
  const { t } = useLocale();

  const values = data && redactSettings(data);
  if (!values || !Object.keys(values).length) return <span className="hint">{t('None')}</span>;
  return (
    <details>
      <summary>{t('Metadata')}</summary>
      <pre>{JSON.stringify(values, null, 2)}</pre>
    </details>
  );
}

export function Balances({ items }: { items: BalanceRecord[] }) {
  const { t, amount } = useLocale();

  return (
    <Records
      label={t('Balance snapshots')}
      items={items}
      pageSize={25}
      identify={(item) => JSON.stringify([item.provider, item.asset, item.snapshotAt])}
      empty={
        <Empty title={t('No balance snapshots')}>
          <p className="muted">
            {t(
              'Check the asset filter and private stream settings. No record does not mean a zero balance.',
            )}
          </p>
        </Empty>
      }
      columns={[
        {
          title: t('Asset'),
          width: '17%',
          sort: (item) => item.asset,
          cell: (item) => (
            <>
              {item.asset}
              <span className="hint block">{resourceLabel(item.provider)}</span>
            </>
          ),
        },
        { title: t('Available'), numeric: true, cell: (item) => amount(item.available) },
        { title: t('Total'), numeric: true, cell: (item) => amount(item.total) },
        {
          title: t('Snapshot'),
          sort: (item) => item.snapshotAt,
          cell: (item) => <Timestamp value={item.snapshotAt} />,
          width: '24%',
        },
        {
          title: t('Record'),
          cell: (item) => (
            <details>
              <summary>{t('Show details')}</summary>
              <div className="stack-sm">
                <span>
                  {t('Created')} <Timestamp value={item.createdAt} />
                </span>
                <span>
                  {t('Updated')} <Timestamp value={item.updatedAt} />
                </span>
                <Metadata data={item.metadata} />
              </div>
            </details>
          ),
        },
      ]}
    />
  );
}

export function ProviderBalances({ name }: { name: string }) {
  const { t } = useLocale();

  const [asset, setAsset] = useState('');
  const [filter, setFilter] = useState('');
  const [limit, setLimit] = useState(50);
  const balances = useProviderBalancesQuery(name, { asset: filter, limit }, true);
  const latest = balances.data?.balances[0];
  return (
    <div className="stack">
      <div className="between">
        <h2>{t('Account balances')}</h2>
        <Refresh queries={[balances]} label={t('Refresh balances')} />
      </div>
      <p className="hint">
        {t(
          'Records follow the connection name, including any previous account. They are not current buying power.',
        )}
      </p>
      <form
        className="filter-row"
        onSubmit={(event) => {
          event.preventDefault();
          setFilter(asset.trim().toUpperCase());
        }}
      >
        <Field
          label={t('Asset')}
          type="search"
          value={asset}
          onChange={(event) => setAsset(event.target.value)}
        />
        <SelectField
          label={t('Recent records')}
          value={limit}
          onChange={(event) => setLimit(Number(event.target.value))}
        >
          {[25, 50, 100, 200].map((size) => (
            <option key={size} value={size}>
              {size}
            </option>
          ))}
        </SelectField>
        <Button variant="outline" type="submit">
          {t('Filter balances')}
        </Button>
        <Button
          variant="link"
          onClick={() => {
            setAsset('');
            setFilter('');
            setLimit(50);
          }}
        >
          {t('Reset filters')}
        </Button>
      </form>
      <QueryNotice query={balances} label={t('Balances')} />
      {balances.data && (
        <>
          <p className="hint" role="status">
            {filter
              ? t('{count} returned for {asset}', { count: balances.data.count, asset: filter })
              : t('{count} returned', { count: balances.data.count })}
            {latest && (
              <>
                {' '}
                · {t('Latest snapshot')} <Timestamp value={latest.snapshotAt} />
              </>
            )}
          </p>
          <Balances key={filter + ':' + limit} items={balances.data.balances} />
        </>
      )}
    </div>
  );
}
