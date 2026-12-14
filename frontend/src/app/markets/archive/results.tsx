'use client';
import { useState, useMemo, useRef, useLayoutEffect, type ReactNode } from 'react';
import { Timeline, type Series } from '@/components/timeline/timeline';
import { Download } from 'lucide-react';
import { useMarketEventsQuery, useReplayExportMutation } from '@/lib/hooks/use-markets';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import type { MarketCursor, MarketWindow, MarketInstrument, MarketSlice } from '@/lib/types';
import { useToast } from '@/components/ui/toast-provider';
import { downloadText } from '@/lib/display';
import { isBar, isStream, feedName, priceUnit, sizeUnit } from '@/lib/markets';
import { GapList } from '@/components/market/tasks';
import { SpanText } from '@/components/market/period';
import { useLocale } from '@/components/providers/locale-provider';
import { Records } from '@/components/records';
import { Button } from '@/components/ui/button';
import { Empty, Notice, QueryNotice, Timestamp, Failure, Refresh } from '@/components/feedback';

function EventRows({ item, data }: { item: MarketInstrument; data: MarketSlice }) {
  const ui = useLocale();
  const { t, amount, label } = ui;
  const { items, feed } = data;
  const isRate = feed === 'funding';
  const price = isRate
    ? t('Funding rate · ratio')
    : t(isBar(feed) ? 'Closing price' : 'Price') +
      ' · ' +
      ((feed === 'delivery' ? item.quote : priceUnit(item)) ?? t('Not reported'));
  const quantity = t('Volume') + ' · ' + (sizeUnit(item, ui) ?? t('Not reported'));
  return (
    <Records
      label={t('Archived observations')}
      items={items}
      identify={(i) => i.time + ':' + i.sequence}
      pageSize={25}
      dense
      empty={
        <Empty title={t('No local events in this range.')}>
          <p>{t('Check the feed and interval or fetch missing data.')}</p>
        </Empty>
      }
      columns={[
        {
          title: t(isBar(feed) ? 'Bar open' : 'Event time'),
          width: '23%',
          cell: (r) => <Timestamp value={r.time} />,
        },
        {
          title: price,
          cell: (r) => (
            <>
              {amount(r.price)}
              {isBar(feed) && (
                <span className="block hint">
                  {t('Open / high / low')}: {[r.open, r.high, r.low].map(ui.amount).join(' / ')}
                </span>
              )}
            </>
          ),
          numeric: true,
        },
        ...(!isRate && feed !== 'delivery' && feed !== 'mark1m'
          ? [
              {
                title: quantity,
                cell: (r: MarketSlice['items'][number]) => (
                  <>
                    {amount(r.quantity)}{' '}
                    {r.side && <span className="hint block">{label(r.side)}</span>}
                  </>
                ),
                numeric: true,
              },
            ]
          : []),
        {
          title: t('Sequence'),
          cell: (r) => (
            <code>
              {r.sequence}
              {r.firstId && r.lastId && (
                <span className="hint block">
                  {r.firstId}–{r.lastId}
                </span>
              )}
            </code>
          ),
        },
        {
          title: t('Source'),
          width: '26%',
          cell: (r) => (
            <>
              <code>{r.origin}</code>
              <span className="block hint">
                {t('Received')}: <Timestamp value={r.received} />
              </span>
            </>
          ),
        },
      ]}
    />
  );
}

function LocalPlot({ item, data }: { item: MarketInstrument; data: MarketSlice }) {
  const ui = useLocale();
  const { t } = ui;
  const points = useMemo(
    () =>
      data.items.map((p) => ({
        time: p.time,
        sequence: p.sequence,
        kind: data.feed,
        price: p.price,
        volume: p.quantity,
      })),
    [data.items, data.feed],
  );
  const fee = data.feed === 'funding';
  const price = data.feed === 'delivery' ? item.quote : priceUnit(item);
  const series: Series[] = [
    {
      metric: 'price',
      label: fee ? t('Funding rates') : isBar(data.feed) ? t('Closing price') : t('Price'),
      unit: fee ? t('Ratio') : (price ?? t('Not reported')),
    },
  ];
  if (data.items.some((r) => r.quantity !== undefined))
    series.push({
      metric: 'volume',
      label: t('Volume'),
      unit: sizeUnit(item, ui) ?? t('Not reported'),
    });
  return (
    <Timeline
      source="archive"
      title={item.key + ' · ' + feedName(data.feed, ui)}
      timeBase={t(
        isBar(data.feed) ? 'Archive indexed by bar open time · UTC' : 'Exchange event time · UTC',
      )}
      points={points}
      gaps={data.gaps}
      series={series}
    />
  );
}

// Export covers the entire time range. Switching batches can unmount all
// cells, but must not detach the pending download or its error feedback.
function ReplayToolbar({
  range,
  ready,
  children,
}: {
  range: MarketWindow;
  ready: boolean;
  children: ReactNode;
}) {
  const { t } = useLocale();
  const replay = useReplayExportMutation();
  const screen = useReviewScope();
  const { show } = useToast();
  const action = useRef<HTMLButtonElement>(null);
  const group = useRef<HTMLDivElement>(null);
  const follow = useRef(false);
  const [used, setUsed] = useState(false);
  const blocked = replay.isPending || !ready;

  useLayoutEffect(() => {
    if (replay.isPending) {
      const session = new AbortController();
      const stop = () => {
        follow.current = false;
      };
      for (const name of ['wheel', 'touchstart', 'pointerdown', 'keydown', 'focusin'])
        window.addEventListener(name, stop, { passive: true, signal: session.signal });
      return () => session.abort();
    }
    const button = action.current;
    if (!replay.error || !button || !follow.current) return;
    // An intervening interaction takes precedence over a late failure.
    if (document.activeElement !== button && document.activeElement !== document.body) return;
    const rect = button.getBoundingClientRect();
    if (
      button.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2))
    )
      group.current?.scrollIntoView({ block: 'center', inline: 'nearest' });
  }, [replay.error, replay.isPending]);

  // Rechecking changed coverage clears the query. Keep the same focusable
  // control until the next reading, without holding the downloaded file.
  if (!ready && !used) return null;
  return (
    <div className="between">
      <div className="stack-sm" ref={group}>
        <div>
          <Button
            ref={action}
            variant="outline"
            aria-disabled={blocked}
            aria-busy={replay.isPending}
            onClick={() => {
              if (blocked) return;
              setUsed(true);
              follow.current = true;
              const { active } = screen.capture();
              replay.mutate(range, {
                onSuccess: ({ text, gaps }) => {
                  // The browser can leave before the mutation observer detaches.
                  replay.reset();
                  if (!active()) return;
                  downloadText(text, 'meltica-replay', 'ndjson', 'application/x-ndjson');
                  show({
                    title: 'Replay download requested',
                    description: ({ t, amount }) =>
                      t('{key} · Unverified intervals in file: {count}', {
                        key: range.key,
                        count: amount(gaps.length),
                      }),
                    variant: gaps.length ? undefined : 'success',
                  });
                },
              });
            }}
          >
            <Download aria-hidden />
            {t(replay.isPending ? 'Preparing replay…' : 'Export replay · NDJSON')}
          </Button>
        </div>
        <p className="hint">{t('Entire range with gap records. Maximum 250,000 events.')}</p>
        <Failure error={replay.error} title={t('Cannot export replay')} />
      </div>
      {children}
    </div>
  );
}

export function Results({
  item,
  window: range,
  collecting,
}: {
  item: MarketInstrument;
  window: MarketWindow;
  collecting: boolean;
}) {
  const ui = useLocale();
  const { t } = ui;
  const [trail, setCursors] = useState<MarketCursor[]>();
  const cursors = trail ?? [];
  const query = useMarketEventsQuery(range, cursors.at(-1), collecting);
  const data = query.data;
  const paged = trail !== undefined || !!data?.next;
  const next = query.isError || query.isFetching ? undefined : data?.next;
  return (
    <section className="sheet">
      <div className="inset stack">
        <div className="between">
          <h2>{t('Local events')}</h2>
          <Refresh queries={[query]} />
        </div>
        <div className="stack-sm">
          <strong>
            {range.key} · {feedName(range.feed, ui)}
          </strong>
          <SpanText span={range} />
        </div>
        <QueryNotice query={query} label={t('Local events')} />
        {data && (
          <>
            <GapList gaps={data.gaps} />
            {data.gaps.length === 0 && (
              <p className="hint">{t('The archive reports no gaps for this range.')}</p>
            )}
            {isStream(range.feed) && (
              <p className="hint">
                {t('Event time and exchange sequence determine replay order.')}
              </p>
            )}
          </>
        )}
        <ReplayToolbar range={range} ready={!!data || paged}>
          {paged && (
            <div className="cluster">
              <Button
                size="sm"
                variant="outline"
                aria-disabled={!cursors.length}
                onClick={() => cursors.length && setCursors(cursors.slice(0, -1))}
              >
                {t('Previous batch')}
              </Button>
              <span role="status">{t('Batch {index}', { index: cursors.length + 1 })}</span>
              <Button
                size="sm"
                variant="outline"
                aria-disabled={!next}
                onClick={() => next && setCursors([...cursors, next])}
              >
                {t('Next batch')}
              </Button>
            </div>
          )}
        </ReplayToolbar>
        {data && (
          <>
            {(cursors.length > 0 || data.next) && (
              <Notice>
                {t(
                  'Only this batch is plotted and listed. Narrow the interval to inspect a different time range.',
                )}
              </Notice>
            )}
            {data.items.length > 0 && <LocalPlot key={cursors.length} item={item} data={data} />}
          </>
        )}
      </div>
      {data && <EventRows key={cursors.length} item={item} data={data} />}
    </section>
  );
}
