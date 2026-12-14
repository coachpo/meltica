'use client';
import { resourceLabel } from '@/lib/display';
import { useLocale } from '@/components/providers/locale-provider';

import { useState, useDeferredValue } from 'react';
import { X } from 'lucide-react';
import { useProviderView, type ProviderInventory } from '@/lib/hooks/use-providers';
import { Button } from '@/components/ui/button';
import { CheckField, Field } from '@/components/fields';
import { QueryNotice, Refresh, Notice } from '@/components/feedback';
import { Pagination } from '@/components/pagination';
import { findInstruments, InstrumentFacts } from '@/components/instruments';

export function SymbolPicker({
  name,
  inventory,
  symbols,
  change,
}: {
  name: string;
  inventory: ProviderInventory;
  symbols: string[];
  change: (symbols: string[]) => void;
}) {
  const { t } = useLocale();

  const [filter, setFilter] = useState('');
  const [paging, setPaging] = useState({ offset: 0, limit: 10 });
  const search = useDeferredValue(filter);
  const { query: provider, item, verified } = useProviderView(name, inventory);
  const items = item?.instruments ?? [];
  const enabled = items.length <= 400 || search.trim().length >= 2;
  const matches = enabled ? findInstruments(items, search) : [];
  const { limit } = paging;
  const offset = Math.min(
    paging.offset,
    Math.max(0, Math.ceil(matches.length / limit) - 1) * limit,
  );
  const selected = new Set(symbols);
  const remove = (symbol: string) => change(symbols.filter((item) => item !== symbol));
  const pending = search !== filter;
  const ready = verified && !!item?.running && !pending;
  const available =
    verified && item?.running && symbols.length ? new Set(items.map((i) => i.symbol)) : undefined;
  const missing = available ? symbols.filter((s) => !available.has(s)) : [];
  return (
    <div className="scope-picker stack-sm">
      <QueryNotice query={provider} label={t('{name} catalog', { name: resourceLabel(name) })} />
      <div className="between">
        <strong>{t('{count} selected', { count: symbols.length })}</strong>
        <Refresh
          queries={verified ? [inventory] : [inventory, provider]}
          maxAge={30_000}
          unverified={!verified}
          label={t('Refresh {name} symbols', { name: resourceLabel(name) })}
        />
      </div>
      {item && !verified && (
        <Notice tone="warning">{t('The current catalog has not been verified.')}</Notice>
      )}
      {!!missing.length && (
        <Notice tone="warning">
          {t('Not in the current catalog: {symbols}', { symbols: missing.join(', ') })}
        </Notice>
      )}
      {!!symbols.length && (
        <div className="scope-selected cluster">
          {symbols.map((symbol) => (
            <Button
              variant="outline"
              size="sm"
              key={symbol}
              onClick={() => remove(symbol)}
              aria-label={t('Remove {type}', { type: symbol })}
            >
              {symbol}
              <X aria-hidden />
            </Button>
          ))}
          <Button variant="link" onClick={() => change([])}>
            {t('Clear selection')}
          </Button>
        </div>
      )}
      <Field
        type="search"
        label={t('Find symbols on {name}', { name: resourceLabel(name) })}
        value={filter}
        hint={
          items.length > 400
            ? t('Enter at least two characters to filter this catalog.')
            : t('Search by symbol, base or quote.')
        }
        onChange={(event) => {
          setFilter(event.target.value);
          setPaging({ offset: 0, limit });
        }}
      />
      {enabled && provider.data && (
        <div className="between">
          <span className="hint" role="status">
            {t('{count} matches', { count: matches.length })}
          </span>
          <Button
            variant="outline"
            size="sm"
            disabled={!ready || !matches.length}
            onClick={() =>
              change([...new Set([...symbols, ...matches.map((item) => item.symbol)])])
            }
          >
            {t('Select all matches')}
          </Button>
        </div>
      )}
      {!!matches.length && (
        <Pagination
          label={t('Find symbols on {name}', { name: resourceLabel(name) })}
          result={{ total: matches.length }}
          offset={offset}
          limit={limit}
          onChange={(offset, limit) => setPaging({ offset, limit })}
        >
          <ul className="divide">
            {matches.slice(offset, offset + limit).map((item) => (
              <li key={item.symbol} className="symbol-row">
                <CheckField
                  label={item.symbol}
                  checked={selected.has(item.symbol)}
                  disabled={!ready}
                  onChange={(event) =>
                    event.target.checked ? change([...symbols, item.symbol]) : remove(item.symbol)
                  }
                />
                <details>
                  <summary>
                    {item.type} · {item.baseCurrency}/{item.quoteCurrency}
                  </summary>
                  <InstrumentFacts instrument={item} />
                </details>
              </li>
            ))}
          </ul>
        </Pagination>
      )}
    </div>
  );
}
