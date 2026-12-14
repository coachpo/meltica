'use client';
import { useLocale } from '@/components/providers/locale-provider';

import { useDeferredValue, useState } from 'react';
import { Empty, Notice } from '@/components/feedback';
import { Filters, SelectField } from '@/components/fields';
import { InstrumentFacts, findInstruments } from '@/components/instruments';
import { Pagination } from '@/components/pagination';
import type { Instrument, ProviderStatus } from '@/lib/types';

export function InstrumentBrowser({
  items,
  status,
}: {
  items: Instrument[];
  status?: ProviderStatus;
}) {
  const { t } = useLocale();

  const [filter, setFilter] = useState('');
  const [choice, choose] = useState('');
  const [paging, setPaging] = useState({ offset: 0, limit: 120 });
  const search = useDeferredValue(filter);
  const matches = findInstruments(items, search);
  const { limit } = paging;
  const offset = Math.min(
    paging.offset,
    Math.max(0, Math.ceil(matches.length / limit) - 1) * limit,
  );
  const visible = matches.slice(offset, offset + limit);
  const current = visible.find((i) => i.symbol === choice) ?? visible[0];
  if (!items.length)
    return (
      <Empty title={t('No instruments')}>
        <p>
          {status === undefined
            ? t('Refresh the connection to check the catalog.')
            : status === 'starting'
              ? t('Waiting for this connection’s instrument catalog.')
              : status === 'running'
                ? t('Refresh the catalog after the provider publishes its first instruments.')
                : t('Start this provider to load its instrument catalog.')}
        </p>
      </Empty>
    );
  return (
    <div className="stack">
      {status && status !== 'running' && (
        <Notice tone="warning">
          {t(
            status === 'starting'
              ? 'Starting. Instrument details are from the last connection.'
              : 'This provider is stopped. Instrument details are from the last connection.',
          )}
        </Notice>
      )}
      <div className="form-grid items-start">
        <div className="stack">
          <Filters
            search={filter}
            label={t('Symbol, base or quote')}
            change={(value) => {
              setFilter(value);
              setPaging({ offset: 0, limit });
              choose('');
            }}
          />
          <p className="hint" role="status">
            {t('{visible} of {total} instruments', {
              visible: matches.length,
              total: items.length,
            })}
          </p>
          {visible.length > 0 && (
            <>
              <SelectField
                label={t('Instrument')}
                size={Math.min(10, visible.length + 1)}
                value={current.symbol}
                onChange={(event) => choose(event.target.value)}
              >
                {visible.map((item) => (
                  <option key={item.symbol} value={item.symbol}>
                    {item.symbol}
                  </option>
                ))}
              </SelectField>
              <Pagination
                label={t('Instrument')}
                result={{ total: matches.length }}
                offset={offset}
                limit={limit}
                options={[25, 50, 120]}
                onChange={(offset, limit) => {
                  setPaging({ offset, limit });
                  choose('');
                }}
              />
            </>
          )}
        </div>
        {current ? (
          <InstrumentFacts instrument={current} />
        ) : (
          <p>{t('No instruments match. Try another symbol or currency.')}</p>
        )}
      </div>
    </div>
  );
}
