'use client';
import type { ReactNode } from 'react';
import { Timestamp } from '@/components/feedback';
import { Facts } from '@/components/records';
import type { Presentation } from '@/lib/locale';
import { useLocale } from '@/components/providers/locale-provider';
import type { MarketInstrument } from '@/lib/types';
import { activeListing } from '@/lib/markets';
import { Status } from '@/components/states';

export function observationRows(item: MarketInstrument, t: Presentation['t']) {
  const terms = item.listed ? item.observedAt : item.retainedTermsAt;
  const rows: [string, ReactNode][] = [
    [t('Terms observed'), <Timestamp key="terms" value={terms} />],
  ];
  if (!item.listed) {
    rows.push([t('Absent from catalog'), <Timestamp key="check" value={item.observedAt} />]);
  }
  return rows;
}

export function MarketObservation({ item }: { item: MarketInstrument }) {
  const { t } = useLocale();
  return <Facts rows={observationRows(item, t)} />;
}

export function ListingState({ item, now }: { item: MarketInstrument; now: number }) {
  const { t, label } = useLocale();
  const ended = !!item.expires && item.expires <= now;
  const open = activeListing(item, now);
  return (
    <Status tone={open ? 'ok' : 'neutral'}>
      {!item.listed
        ? t('Delisted')
        : ended
          ? t('Expired')
          : open
            ? t('Listed')
            : item.state === 'live' || item.state === 'TRADING'
              ? t('Not yet open')
              : label(item.state)}
    </Status>
  );
}
export function MarketModel({ item }: { item: MarketInstrument }) {
  const { t } = useLocale();
  return (
    <span>
      {t(
        item.model === 'quotes'
          ? 'Market data only'
          : item.model === 'spot'
            ? 'Spot simulation'
            : item.model === 'longOption'
              ? 'Long options only'
              : 'Futures simulation',
      )}
    </span>
  );
}
