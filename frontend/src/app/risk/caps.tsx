'use client';
import { resourceLabel } from '@/lib/display';

import { useId } from 'react';
import { Plus, Trash2 } from 'lucide-react';
import { useLocale } from '@/components/providers/locale-provider';
import { Button } from '@/components/ui/button';
import { Field, type FieldErrors } from '@/components/fields';
import { Records } from '@/components/records';
import {
  useProviderView,
  useProviderInventoryStale,
  useProvidersQuery,
  type ProviderInventory,
} from '@/lib/hooks/use-providers';
import type { OrderLimit } from '@/lib/types';

export function Caps({ rows }: { rows: OrderLimit[] }) {
  const { t, amount } = useLocale();
  return (
    <div className="risk-group inset">
      <div className="stack-sm">
        <h3>{t('Per-order caps')}</h3>
        <p className="hint measure">
          {t(
            'Additional ceilings for one exact provider and symbol. Leave one amount empty to apply only the other. Venue rules still apply.',
          )}
        </p>
      </div>
      <div className="min-w-0">
        <Records
          label={t('Per-order caps')}
          items={rows}
          pageSize={10}
          identify={(row) => JSON.stringify([row.provider, row.symbol])}
          empty={<p className="muted">{t('No additional per-order caps.')}</p>}
          columns={[
            { title: t('Provider'), cell: (row) => resourceLabel(row.provider) },
            { title: t('Symbol'), cell: (row) => <strong className="mono">{row.symbol}</strong> },
            {
              title: t('Quantity cap'),
              cell: (row) => (row.maxQuantity ? amount(row.maxQuantity) : t('Not set')),
              numeric: true,
            },
            {
              title: t('Notional cap'),
              cell: (row) => (row.maxNotional ? amount(row.maxNotional) : t('Not set')),
              numeric: true,
            },
          ]}
        />
      </div>
    </div>
  );
}

type EditProps = { rows: OrderLimit[]; change: (rows: OrderLimit[]) => void; errors?: FieldErrors };
function Row({
  rows,
  change,
  errors,
  index,
  names,
}: { index: number; names: ProviderInventory } & EditProps) {
  const { t } = useLocale();
  const providerList = useId(),
    symbols = useId();
  const stale = useProviderInventoryStale(names);
  const row = rows[index];
  const provider = names.data?.rows.find((p) => p.name === row.provider.trim());
  const { item, verified } = useProviderView(provider?.name, names);
  const items = verified && item?.running ? item.instruments : [];
  const symbol = row.symbol.trim().toUpperCase();
  const matched = items.find((i) => i.symbol === symbol);
  const update = (patch: Partial<OrderLimit>) =>
    change(rows.map((value, i) => (index === i ? { ...value, ...patch } : value)));
  const problem = (field: keyof OrderLimit) => errors?.[`orders.${index}.${field}`];
  return (
    <fieldset className="stack-sm min-w-0">
      <legend className="sr-only">{t('Cap {index}', { index: index + 1 })}</legend>
      <div className="between">
        <strong>{t('Cap {index}', { index: index + 1 })}</strong>
        <Button
          size="sm"
          variant="ghost"
          aria-label={t('Remove cap {index}', { index: index + 1 })}
          onClick={() => change(rows.filter((_, i) => i !== index))}
        >
          <Trash2 aria-hidden />
          {t('Remove')}
        </Button>
      </div>
      <div className="form-grid">
        <Field
          label={t('Provider')}
          required
          list={providerList}
          autoComplete="off"
          error={problem('provider')}
          value={row.provider}
          onChange={(e) => update({ provider: e.target.value })}
          hint={
            row.provider && stale
              ? t('Connection status not verified.')
              : row.provider && names.data && !provider
                ? t(
                    'Provider not in the current gateway. This cap applies only if that exact name is registered.',
                  )
                : t('Use the exact provider name.')
          }
        />
        <datalist id={providerList}>
          {names.data?.rows.map((p) => (
            <option key={p.name} value={p.name} />
          ))}
        </datalist>
        <Field
          label={t('Symbol')}
          required
          list={symbols}
          autoComplete="off"
          value={row.symbol}
          error={problem('symbol')}
          onChange={(e) => update({ symbol: e.target.value })}
          hint={
            symbol && provider && (!verified || !item?.running)
              ? t('The current catalog has not been verified.')
              : symbol && verified && !matched
                ? t('Symbol is not in this connection’s current instrument list.')
                : t('Use the gateway symbol, for example BTC-USDT.')
          }
        />
        <datalist id={symbols}>
          {items
            .filter((item) => item.symbol.includes(symbol))
            .slice(0, 100)
            .map((i) => (
              <option key={i.symbol} value={i.symbol} />
            ))}
        </datalist>
        <Field
          label={t('Quantity cap')}
          inputMode="decimal"
          value={row.maxQuantity}
          error={problem('maxQuantity')}
          hint={matched?.baseCurrency || t('In base currency')}
          onChange={(e) => update({ maxQuantity: e.target.value })}
        />
        <Field
          label={t('Notional cap')}
          inputMode="decimal"
          value={row.maxNotional}
          error={problem('maxNotional')}
          hint={matched?.quoteCurrency || t('In the symbol’s quote currency')}
          onChange={(e) => update({ maxNotional: e.target.value })}
        />
      </div>
    </fieldset>
  );
}

export function EditCaps(props: EditProps) {
  const { t } = useLocale();
  const { rows, change } = props;
  const names = useProvidersQuery(rows.length > 0);
  return (
    <fieldset className="fields">
      <legend>{t('Per-order caps')}</legend>
      <p className="hint">
        {t(
          'Additional ceilings for one exact provider and symbol. Leave one amount empty to apply only the other. Venue rules still apply.',
        )}
      </p>
      {rows.map((_, index) => (
        <Row key={index} names={names} index={index} {...props} />
      ))}
      <Button
        className="justify-self-start"
        variant="outline"
        onClick={(event) => {
          const section = event.currentTarget.closest('fieldset');
          change([...rows, { provider: '', symbol: '', maxQuantity: '', maxNotional: '' }]);
          requestAnimationFrame(() => {
            const first = section
              ?.querySelectorAll('fieldset')
              .item(rows.length)
              ?.querySelector('input');
            first?.focus();
            first?.scrollIntoView({ block: 'center' });
          });
        }}
      >
        <Plus aria-hidden />
        {t('Add a cap')}
      </Button>
    </fieldset>
  );
}
