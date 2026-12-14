'use client';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import type { ReactNode } from 'react';
import { useLocale } from '@/components/providers/locale-provider';
import { useMarketQuery, useQuoteQuery } from '@/lib/hooks/use-markets';
import type { MarketInstrument } from '@/lib/types';
import {
  activeListing,
  archiveHref,
  simulationHref,
  venueName,
  priceUnit,
  feedName,
  sizeUnit,
  isStream,
} from '@/lib/markets';
import { Button } from '@/components/ui/button';
import { Modal } from '@/components/modal';
import { Facts, Records } from '@/components/records';
import { CopyButton, QueryNotice, Timestamp, Refresh } from '@/components/feedback';
import { MarketModel, ListingState, observationRows } from '@/components/market/instrument';
import { useClock } from '@/lib/hooks/use-clock';

function BookTop({ item }: { item: MarketInstrument }) {
  const ui = useLocale();
  const { t, amount } = ui;
  const quote = useQuoteQuery(item.key, true);
  const q = quote.data;
  return (
    <section className="sheet inset stack-sm">
      <div className="between">
        <h3>{t('Public quote')}</h3>
        <Refresh queries={[quote]} maxAge={12_000} />
      </div>
      <QueryNotice query={quote} label={t('Public quote')} />
      {q && (
        <>
          <div className="form-grid">
            <div>
              <div className="label">
                {t('Bid')} · {priceUnit(item)}
              </div>
              <strong className="mono">{amount(q.bid)}</strong>
              <span className="hint block">
                {t('Bid size')}: {amount(q.bidSize)} {sizeUnit(item, ui, q.bidSize)}
              </span>
            </div>
            <div>
              <div className="label">
                {t('Ask')} · {priceUnit(item)}
              </div>
              <strong className="mono">{amount(q.ask)}</strong>
              <span className="hint block">
                {t('Ask size')}: {amount(q.askSize)} {sizeUnit(item, ui, q.askSize)}
              </span>
            </div>
          </div>
          <div className="hint">
            {t('Exchange time')}: {<Timestamp value={q.time} />}
          </div>
          <div className="hint">
            {t('Gateway receipt')}: <Timestamp value={q.received} />
          </div>
        </>
      )}
    </section>
  );
}

function Contract({ item: i }: { item: MarketInstrument }) {
  const ui = useLocale();
  const { t, label, amount } = ui;
  const attrs: [string, ReactNode][] = [
    [t('API market'), venueName(i.venue) + ' · ' + i.segment],
    [t('Product'), label(i.category)],
    [t('Last reported state'), i.state],
    ...observationRows(i, t),
    [t('Base currency'), i.base],
    [t('Quote currency'), i.quote],
    [t('Settlement currency'), i.settle],
    [t('Listing time'), <Timestamp key="listed" value={i.listedAt} />],
  ];
  if (i.continuousAt)
    attrs.push([t('Continuous trading'), <Timestamp key="open" value={i.continuousAt} />]);
  if (i.family) attrs.push([t('Family'), i.family]);
  if (i.expires) attrs.push([t('Expires'), <Timestamp key="expiry" value={i.expires} />]);
  if (i.contractType) attrs.push([t('Contract type'), label(i.contractType)]);
  if (i.face) attrs.push([t('Contract value'), amount(i.face) + ' ' + (i.faceCurrency ?? '')]);
  if (i.multiplier) attrs.push([t('Multiplier'), amount(i.multiplier)]);
  if (i.option)
    attrs.push(
      [t('Option right'), t(i.option === 'C' ? 'Call' : 'Put')],
      [t('Strike'), amount(i.strike) + ' ' + (i.quote ?? '')],
    );
  if (i.assetClass) attrs.push([t('Asset class'), i.assetClass]);
  if (i.rule) attrs.push([t('Trading rule'), i.rule]);
  const terms: [string, string | number | undefined][] = [
    [t('Price increment'), i.tick],
    [t('Quantity increment'), i.step],
    [t('Minimum quantity'), i.minimum],
    [t('Maximum quantity'), i.maximum],
    [t('Market minimum'), i.marketMinimum],
    [t('Market maximum'), i.marketMaximum],
    [t('Market step'), i.marketStep],
    [t('Minimum price'), i.minPrice],
    [t('Maximum price'), i.maxPrice],
    [t('Minimum notional'), i.minNotional],
    [t('Maximum notional'), i.maxNotional],
    [t('Minimum market notional'), i.minMarketNotional],
    [t('Maximum market notional'), i.maxMarketNotional],
    [t('Notional window · min'), i.notionalMinutes],
    [t('Market cap · USDT'), i.marketCapUsdt],
    [t('Limit cap · USD'), i.maxLimitUsd],
    [t('Market cap · USD'), i.maxMarketUsd],
    [t('Bid lower multiple'), i.bidLower],
    [t('Bid upper multiple'), i.bidUpper],
    [t('Ask lower multiple'), i.askLower],
    [t('Ask upper multiple'), i.askUpper],
    [t('Price window · min'), i.bandMinutes],
    [t('Order cap'), i.maxOrders],
  ];
  return (
    <>
      <section className="stack-sm">
        <h3>{t('Contract terms')}</h3>
        <Facts rows={attrs} />
      </section>
      <section className="stack-sm">
        <h3>{t('Exchange constraints')}</h3>
        <p className="hint">
          {t('Last reported terms, not historical rules or account permissions.')}
        </p>
        <Facts
          rows={terms
            .filter(([, v], n) => v !== undefined || n < 2)
            .map(([k, v]) => [k, amount(v)])}
        />
        {i.tickBands?.length ? (
          <Records
            items={i.tickBands}
            label={t('Price bands')}
            identify={(row) => row.minPx}
            columns={[
              { title: t('From'), cell: (row) => amount(row.minPx), numeric: true },
              { title: t('To'), cell: (row) => amount(row.maxPx), numeric: true },
              { title: t('Price increment'), cell: (row) => amount(row.tickSz), numeric: true },
            ]}
          />
        ) : null}
        {i.orderTypes?.length ? (
          <p>
            <span className="hint">{t('Exchange order types')} </span>
            <code>{i.orderTypes.join(' · ')}</code>
          </p>
        ) : null}
      </section>
    </>
  );
}

export function InstrumentDetails({ market, close }: { market: string; close: () => void }) {
  const ui = useLocale();
  const { t } = ui;
  const q = useMarketQuery(market);
  const i = q.data;
  const now = useClock();
  const active = i && activeListing(i, now);
  const feed = i?.feeds.find(isStream);
  return (
    <Modal
      size="inspector"
      title={i?.nativeId ?? t('Instrument')}
      description={market}
      onClose={close}
      footer={
        i && (
          <>
            {i.model !== 'quotes' && (
              <>
                <Button variant="outline" asChild>
                  <Link href={simulationHref('backtest', { key: i.key })}>{t('Backtest')}</Link>
                </Button>
                {active && feed && (
                  <Button variant="outline" asChild>
                    <Link href={simulationHref('paper', { key: i.key, feed })}>
                      {t('Paper trade')}
                    </Link>
                  </Button>
                )}
              </>
            )}
            <Button asChild>
              <Link href={archiveHref(i)}>{t('Open archive')}</Link>
            </Button>
          </>
        )
      }
    >
      <div className="stack-lg">
        <QueryNotice query={q} label={t('Instrument')} />
        {i && (
          <>
            <div className="between">
              <div className="cluster">
                <ListingState item={i} now={now} />
                <MarketModel item={i} />
              </div>
              <CopyButton value={i.key} label={t('Copy instrument key')} />
            </div>
            {active && <BookTop item={i} />}
            {!active && (
              <p className="hint">
                {t(
                  'The cached listing is not open for recording or paper trading. Check discovery for changes.',
                )}
              </p>
            )}
            <div>
              <h3>{t('Public data feeds')}</h3>
              <div className="cluster">
                {i.feeds.map((feed) => (
                  <Button variant="link" key={feed} asChild>
                    <Link href={archiveHref({ key: i.key, feed })}>{feedName(feed, ui)}</Link>
                  </Button>
                ))}
              </div>
            </div>
            <Contract item={i} />
          </>
        )}
      </div>
    </Modal>
  );
}
