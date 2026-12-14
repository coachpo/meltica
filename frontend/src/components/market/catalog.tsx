'use client';
import { useRef, useState } from 'react';
import { Search, ScanSearch } from 'lucide-react';
import { CheckField, Field, SelectField } from '@/components/fields';
import { Empty, QueryNotice, Refresh } from '@/components/feedback';
import { Records } from '@/components/records';
import { Pagination } from '@/components/pagination';
import { Button } from '@/components/ui/button';
import { Modal } from '@/components/modal';
import { useLocale } from '@/components/providers/locale-provider';
import { useMarketSelection, useMarketsQuery } from '@/lib/hooks/use-markets';
import type { MarketSearch } from '@/lib/api/markets';
import type { MarketInstrument } from '@/lib/types';
import { venueName, categories } from '@/lib/markets';
import { ScopeSelect, Discovery, discoveryScope } from './discovery';
import { ListingState, MarketModel } from './instrument';
import { useClock } from '@/lib/hooks/use-clock';

export function MarketTable({ onChoose }: { onChoose: (item: MarketInstrument) => void }) {
  const { t, label, amount, date } = useLocale();
  const search = useRef<HTMLInputElement>(null);
  const [draft, setDraft] = useState('');
  const [filter, setFilter] = useState<MarketSearch>({ limit: 25, offset: 0 });
  const [discovering, discover] = useState(false);
  const query = useMarketsQuery(filter);
  const select = useMarketSelection(onChoose);
  const now = useClock();
  function apply(next: MarketSearch) {
    setFilter({ ...filter, q: draft.trim() || undefined, offset: 0, ...next });
  }
  const { limit = 25, offset = 0 } = filter;
  const filtered = !!(
    filter.venue ||
    filter.segment ||
    filter.category ||
    filter.family ||
    filter.q ||
    filter.retired
  );
  return (
    <section className="sheet">
      <div className="inset stack">
        <div className="between">
          <div className="between grow">
            <h2 className="text-lg sm:text-xl">{t('Instrument catalog')}</h2>
            <Refresh queries={[query]} />
          </div>
          <Button onClick={() => discover(true)}>
            <ScanSearch aria-hidden />
            {t('Discover instruments')}
          </Button>
        </div>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            apply({});
          }}
          className="stack-sm"
        >
          <div className="filter-row">
            <Field
              ref={search}
              type="search"
              label={t('Exchange instrument ID')}
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
            />
            <ScopeSelect
              includeAll
              value={filter}
              change={(s) => apply({ ...s, family: undefined })}
            />
            <SelectField
              label={t('Product')}
              value={filter.category ?? ''}
              onChange={(e) => apply({ category: e.target.value || undefined })}
            >
              <option value="">{t('All products')}</option>
              {categories.map((c) => (
                <option key={c} value={c}>
                  {label(c)}
                </option>
              ))}
            </SelectField>
            <Button type="submit" variant="outline">
              <Search aria-hidden />
              {t('Search')}
            </Button>
          </div>
          <div className="cluster">
            <CheckField
              label={t('Include delisted instruments')}
              checked={!!filter.retired}
              onChange={(e) => apply({ retired: e.target.checked })}
            />
            {filter.family && (
              <Button
                variant="link"
                onClick={() => {
                  apply({ family: undefined });
                  search.current?.focus();
                }}
              >
                {filter.family} · {t('Clear family')}
              </Button>
            )}
            {filter.q && <span className="mono">{filter.q}</span>}
            {filtered && (
              <Button
                variant="link"
                onClick={() => {
                  setFilter({ offset: 0, limit });
                  setDraft('');
                  search.current?.focus();
                }}
              >
                {t('Clear filters')}
              </Button>
            )}
          </div>
        </form>
        <QueryNotice query={query} label={t('Instrument catalog')} />
      </div>
      <Pagination
        label={t('Public instruments')}
        showRange
        result={query.data}
        offset={offset}
        limit={limit}
        onChange={(offset, limit) => setFilter({ ...filter, offset, limit })}
      >
        {query.data && (
          <Records
            items={query.data.items}
            identify={(i) => i.key}
            label={t('Public instruments')}
            dense
            empty={
              <Empty
                title={t(
                  filtered
                    ? 'No instruments match these filters.'
                    : 'No active listings in this catalog.',
                )}
              >
                <p>
                  {t(
                    filtered
                      ? 'Clear the filters or discover the relevant market.'
                      : 'Discover an exchange market or include delisted instruments.',
                  )}
                </p>
              </Empty>
            }
            columns={[
              {
                title: t('Instrument'),
                width: '28%',
                cell: (item) => (
                  <>
                    <Button
                      variant="link"
                      onClick={() => select(item, query.dataUpdatedAt)}
                      aria-label={t('Inspect {key}', { key: item.key })}
                    >
                      {item.nativeId}
                    </Button>
                    <span className="hint block">
                      {venueName(item.venue)} · {item.segment}
                      {item.family ? ' / ' + item.family : ''}
                    </span>
                  </>
                ),
              },
              {
                title: t('Product'),
                cell: (item) => (
                  <>
                    {label(item.category)}
                    <span className="hint block">
                      {item.contractType && label(item.contractType)}{' '}
                      {item.option ? t(item.option === 'C' ? 'Call' : 'Put') : ''}{' '}
                      {item.strike && amount(item.strike)}
                    </span>
                  </>
                ),
              },
              {
                title: t('Quote / settlement'),
                cell: (item) => (
                  <>
                    {item.quote ?? '—'} / {item.settle ?? '—'}
                  </>
                ),
              },
              { title: t('Listing'), cell: (item) => <ListingState item={item} now={now} /> },
              {
                title: t('Expiry · UTC'),
                cell: (item) =>
                  item.expires ? (
                    <time dateTime={new Date(item.expires).toISOString()} className="mono">
                      {date(item.expires, 'date')} {date(item.expires, 'time')}
                    </time>
                  ) : (
                    '—'
                  ),
              },
              {
                title: t('Local capabilities'),
                width: '18%',
                cell: (item) => <MarketModel item={item} />,
              },
            ]}
          />
        )}
      </Pagination>
      {discovering && (
        <Discovery
          initial={discoveryScope(filter)}
          close={() => discover(false)}
          done={(scope) => {
            setFilter({ limit, offset: 0, ...scope });
            setDraft('');
            discover(false);
          }}
        />
      )}
    </section>
  );
}

export function MarketPicker({
  onChoose,
  close,
  description,
}: {
  description?: string;
  onChoose: (item: MarketInstrument) => void;
  close: () => void;
}) {
  const { t } = useLocale();
  return (
    <Modal title={t('Choose an instrument')} description={description} size="wide" onClose={close}>
      <MarketTable
        onChoose={(item) => {
          onChoose(item);
          close();
        }}
      />
    </Modal>
  );
}
