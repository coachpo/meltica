'use client';
import { useLocale } from './providers/locale-provider';
import type { Instrument } from '@/lib/types';
import { Facts } from './records';

export function findInstruments(items: readonly Instrument[], value: string) {
  const q = value.trim().toUpperCase();
  if (!q) return items;
  return items.filter((item) =>
    [item.symbol, item.baseCurrency, item.quoteCurrency].some((x) => x.toUpperCase().includes(q)),
  );
}

export function InstrumentFacts({ instrument: i }: { instrument: Instrument }) {
  const { t, amount, label } = useLocale();
  return (
    <div className="stack-sm">
      <strong>{i.symbol}</strong>
      <Facts
        rows={[
          [t('Venue'), i.venue],
          [t('Type'), label(i.type[0]?.toUpperCase() + i.type.slice(1))],
          [t('Base currency'), i.baseCurrency],
          [t('Quote currency'), i.quoteCurrency],
          [t('Price increment'), amount(i.priceIncrement)],
          [t('Quantity increment'), amount(i.quantityIncrement)],
          [t('Price precision'), amount(i.pricePrecision)],
          [t('Quantity precision'), amount(i.quantityPrecision)],
          [t('Notional precision'), amount(i.notionalPrecision)],
          [t('Minimum notional'), amount(i.minNotional)],
          [t('Minimum quantity'), amount(i.minQuantity)],
          [t('Maximum quantity'), amount(i.maxQuantity)],
          ...(i.type === 'spot'
            ? []
            : ([
                [t('Expiry'), i.expiry],
                [t('Contract value'), amount(i.contractValue)],
                [t('Contract currency'), i.contractCurrency],
                [t('Strike'), amount(i.strike)],
                [t('Option type'), i.optionType],
              ] as [string, string | number | undefined][])),
        ]}
      />
    </div>
  );
}
