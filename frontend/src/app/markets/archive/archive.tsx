'use client';
import { useState, useEffect, useRef } from 'react';
import { useSearchParams } from 'next/navigation';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useQueryClient } from '@tanstack/react-query';
import { FolderSearch, HardDrive, ListChecks } from 'lucide-react';
import { useLocale } from '@/components/providers/locale-provider';
import {
  useMarketQuery,
  useMarketInventoryQuery,
  useMarketJobsQuery,
} from '@/lib/hooks/use-markets';
import { queryKeys } from '@/lib/hooks/query-keys';
import { archiveHref, marketHref, feedName, seriesRange, selectedRange } from '@/lib/markets';
import type { MarketInventory } from '@/lib/types';
import { Button } from '@/components/ui/button';
import { Heading, QueryNotice, QueryProblem, Refresh, Empty, Notice } from '@/components/feedback';
import { Filters } from '@/components/fields';
import { Records } from '@/components/records';
import { MarketPicker } from '@/components/market/catalog';
import { TaskReceipts } from '@/components/market/launch-recovery';
import { CollectionTask, TaskList, useTaskInspector } from '@/components/market/tasks';
import { Series } from './series';
import { SpanText } from '@/components/market/period';
import './archive.css';

const inventoryPageSize = 10;
function Inventory({ data }: { data?: MarketInventory }) {
  const ui = useLocale();
  const { t, date, amount } = ui;
  const [search, edit] = useState('');
  const items = data?.series.filter((s) =>
    [s.key, s.feed, feedName(s.feed, ui)]
      .join(' ')
      .toLowerCase()
      .includes(search.trim().toLowerCase()),
  );
  return (
    <section className="sheet">
      <div className="inset stack">
        <div className="between archive-inventory-head">
          <h2>{t('Saved data')}</h2>
          {data ? (
            <span className="cluster hint">
              <HardDrive aria-hidden />
              {t('{count} series · {bytes} bytes with indexes', {
                count: data.series.length,
                bytes: data.bytes,
              })}
            </span>
          ) : (
            <span role="status" className="hint">
              {t('Loading {name}…', { name: t('Saved data') })}
            </span>
          )}
        </div>
        <p className="hint">
          {t(
            'First and last events do not prove continuous coverage. Open a series to inspect the gaps.',
          )}
        </p>
        {(!data || data.series.length > 0 || search) && (
          <Filters search={search} label={t('Filter by market key or feed')} change={edit} />
        )}
      </div>
      {!items ? (
        <div className="archive-placeholder divide" aria-hidden>
          {Array.from({ length: inventoryPageSize }, (_, n) => (
            <div key={n}>
              <span className="skeleton" />
              <span className="skeleton" />
              <span className="skeleton" />
            </div>
          ))}
        </div>
      ) : (
        <Records
          items={items}
          identify={(i) => JSON.stringify([i.key, i.feed])}
          label={t('Saved data')}
          pageSize={inventoryPageSize}
          empty={
            <Empty title={t(search ? 'No series match.' : 'No local events yet.')}>
              {!search && <Link href="/markets">{t('Open market data')}</Link>}
            </Empty>
          }
          columns={[
            {
              title: t('Instrument'),
              width: '28%',
              cell: (i) => (
                <Link className="mono" href={marketHref(i.key)}>
                  {i.key}
                </Link>
              ),
              sort: (i) => i.key,
            },
            { title: t('Feed'), cell: (i) => feedName(i.feed, ui), sort: (i) => i.feed },
            {
              title: t('First · UTC'),
              cell: (i) => (
                <span className="mono">
                  {date(i.first, 'date')} {date(i.first, 'time')}
                </span>
              ),
              sort: (i) => i.first,
            },
            {
              title: t('Last · UTC'),
              cell: (i) => (
                <span className="mono">
                  {date(i.last, 'date')} {date(i.last, 'time')}
                </span>
              ),
              sort: (i) => i.last,
            },
            {
              title: t('Events'),
              cell: (i) => amount(i.count),
              sort: (i) => i.count,
              numeric: true,
            },
            {
              title: t('Range'),
              cell: (i) => <Link href={archiveHref(seriesRange(i))}>{t('Inspect range')}</Link>,
            },
          ]}
        />
      )}
    </section>
  );
}

// A late archive response can add thousands of pixels above the task
// anchor. Preserve an explicit keyboard jump, but stop following as soon
// as the operator scrolls or moves focus elsewhere.
function useTaskAnchor() {
  const anchor = useRef<HTMLElement>(null);
  const preceding = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const section = anchor.current!,
      content = preceding.current!;
    const observer = new ResizeObserver(() => {
      if (document.activeElement === section) section.scrollIntoView({ block: 'start' });
    });
    const follow = () => observer.observe(content);
    const stop = () => observer.disconnect();
    const listeners = new AbortController();
    const opts = { signal: listeners.signal, passive: true };
    section.addEventListener('focus', follow, opts);
    section.addEventListener('blur', stop, opts);
    for (const event of ['wheel', 'touchstart', 'keydown', 'pointerdown'])
      window.addEventListener(event, stop, opts);
    if (document.activeElement === section) follow();
    return () => {
      stop();
      listeners.abort();
    };
  }, []);
  return { anchor, preceding };
}

export function Archive() {
  const { anchor, preceding } = useTaskAnchor();
  const params = useSearchParams();
  const key = params.get('key') ?? '';
  const [picker, show] = useState(false);
  const { t, amount } = useLocale();
  const item = useMarketQuery(key);
  const jobs = useMarketJobsQuery();
  const task = useTaskInspector(jobs);
  const collection =
    jobs.data?.jobs.filter((j) => ['history', 'record', 'paper'].includes(j.kind)) ?? [];
  const current = collection.filter((j) => !j.finished);
  const prior = collection.filter((j) => !!j.finished);
  const inventory = useMarketInventoryQuery(current.length > 0);
  const client = useQueryClient();
  const last = prior.reduce((a, j) => Math.max(a, j.finished ?? 0), 0);
  useEffect(() => {
    if (!last) return;
    void client.invalidateQueries({ queryKey: queryKeys.inventory() });
    void client.invalidateQueries({ queryKey: queryKeys.archivePages() });
  }, [client, last]);
  const period = selectedRange(params);
  const waitingForTimeRange = !!key && inventory.isPending && inventory.fetchStatus !== 'paused';
  const loadingSeries =
    !!key &&
    ((item.isPending && item.fetchStatus !== 'paused') || (!!item.data && waitingForTimeRange));
  return (
    <div className="page-main">
      <Heading
        title={t('Local archive')}
        back={['/markets', t('Market data')]}
        subtitle={t(
          'Query local data, resume downloads or keep recording public trades on the gateway.',
        )}
      >
        <Refresh queries={[jobs, inventory]} />
        <Button asChild variant="outline">
          <a href="#collection-tasks">
            <ListChecks aria-hidden />
            {t('Active tasks')}
            <span className="mono">
              {jobs.data && !jobs.error && !jobs.failureCount && jobs.fetchStatus !== 'paused'
                ? amount(current.length)
                : jobs.isPending && jobs.fetchStatus !== 'paused'
                  ? '…'
                  : t('Unknown')}
            </span>
          </a>
        </Button>
        <Button onClick={() => show(true)}>
          <FolderSearch aria-hidden />
          {t(key ? 'Change instrument' : 'Choose an instrument')}
        </Button>
      </Heading>
      <div className="page-main" ref={preceding}>
        <TaskReceipts group="archive" />
        {params.get('task') && (
          <CollectionTask key={params.get('task')} id={params.get('task')!} query={jobs} />
        )}
        {key && <QueryProblem query={item} label={t('Instrument')} />}
        {loadingSeries && (
          <section className="sheet inset stack-lg archive-range-loading" aria-busy="true">
            <div className="between">
              <h2>{key}</h2>
              <span className="hint">{t('Checking…')}</span>
            </div>
            <div className="stack-sm">
              <strong>{t('Feed')}</strong>
              <span className="skeleton" aria-hidden />
            </div>
            <div className="stack-sm">
              <strong>{t('Time range · UTC')}</strong>
              {period && <SpanText span={period} />}
              <div className="utc-bounds" aria-hidden>
                {[t('Start · inclusive'), t('End · exclusive')].map((bound) => (
                  <div key={bound} className="stack-sm">
                    <span className="hint">{bound}</span>
                    <div className="utc-parts">
                      <span className="skeleton" />
                      <span className="skeleton" />
                    </div>
                  </div>
                ))}
              </div>
            </div>
          </section>
        )}
        {item.data && !waitingForTimeRange && (
          <>
            {(params.has('from') || params.has('to')) && !period && (
              <Notice tone="warning">{t('Invalid range in link. Select a new range.')}</Notice>
            )}
            <Series
              key={params.toString()}
              item={item.data}
              feed={params.get('feed')}
              range={period}
              series={inventory.data?.series ?? []}
              jobs={collection}
            />
          </>
        )}
        <QueryProblem query={inventory} label={t('Saved data')} />
        {(inventory.data || (inventory.isPending && inventory.fetchStatus !== 'paused')) && (
          <Inventory data={inventory.data} />
        )}
      </div>
      <section
        ref={anchor}
        id="collection-tasks"
        tabIndex={-1}
        aria-labelledby="archive-task-title"
        className="sheet"
      >
        <div className="inset between">
          <h2 id="archive-task-title">{t('Active tasks')}</h2>
          <a href="#work">{t('Back to top')}</a>
        </div>
        <QueryNotice query={jobs} label={t('Collection tasks')} />
        {jobs.data && <TaskList jobs={current} inspect={task.inspect} />}
      </section>
      {jobs.data && (
        <details className="sheet">
          <summary className="inset">
            {t('Recent tasks')} · {amount(prior.length)}
          </summary>
          <TaskList jobs={prior} inspect={task.inspect} finished />
        </details>
      )}
      {task.dialog}
      {picker && (
        <MarketPicker
          close={() => show(false)}
          onChoose={(i) => {
            if (i.key !== key) window.history.pushState(null, '', archiveHref({ key: i.key }));
          }}
        />
      )}
    </div>
  );
}
