'use client';
import { useState, useRef, type Ref } from 'react';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useRouter } from 'next/navigation';
import { ChartLine, Download, Repeat } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { Failure, Heading, QueryNotice, Timestamp, Notice, Refresh } from '@/components/feedback';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { GapList, StopTask, TaskState } from '@/components/market/tasks';
import { MarketObservation } from '@/components/market/instrument';
import { SpanText } from '@/components/market/period';
import {
  Timeline,
  type Series,
  type TimelineControls,
  type TimelineView,
} from '@/components/timeline/timeline';
import { queryKeys } from '@/lib/hooks/query-keys';
import { useExpired, useSnapshotStale } from '@/lib/hooks/use-clock';
import { useLocale } from '@/components/providers/locale-provider';
import { useSimulationQuery, useLaunchSimulation } from '@/lib/hooks/use-simulations';
import { TaskReceipts } from '@/components/market/launch-recovery';
import { acknowledgeTask, useLaunchBlocked, retainTask } from '@/lib/hooks/use-task-receipts';
import { useMarketJobsQuery } from '@/lib/hooks/use-markets';
import type { MarketInstrument, SimulationReport } from '@/lib/types';
import { fetchMarket } from '@/lib/api/markets';
import { downloadJSON, shortHash, resourceLabel } from '@/lib/display';
import {
  priceUnit,
  runHref,
  feedPhase,
  feedName,
  marketHref,
  sizeUnit,
  simulationEventName,
} from '@/lib/markets';
import { PaperDesk } from './paper';
import { Account, Orders, Fills, Trace } from './statements';
import './lab.css';

function Metrics({ report: r }: { report: SimulationReport }) {
  const { t, amount, summary: compact } = useLocale();
  const h = r.header;
  return (
    <dl className="lab-strip">
      {[
        [t('Equity'), compact(h.equity), h.currency],
        [t('Net P&L'), compact(h.pnl), h.currency],
        [t('Max drawdown'), compact(h.maxDrawdownPct), '%'],
        [
          t('Orders / fills'),
          amount(h.orders) + ' / ' + amount(h.fills),
          t('{count} observations', { count: h.observations }),
        ],
      ].map(([label, value, unit], k) => (
        <div key={label}>
          <dt>{label}</dt>
          <dd>
            {!h.observations && k < 3 ? (
              t('Not reported')
            ) : (
              <>
                <span className="mono">{value}</span>
                <span className="hint">{unit}</span>
              </>
            )}
          </dd>
        </div>
      ))}
    </dl>
  );
}
function WindowSummary({ report: r }: { report: SimulationReport }) {
  const { t } = useLocale();
  const h = r.header;
  const last = r.result.curve.at(-1);
  return (
    <div
      role="group"
      aria-label={t('Market data window')}
      className="lab-times hint"
      data-mode={h.mode}
    >
      {h.mode === 'paper' ? (
        <>
          <span>
            {t('First public trade')}: <Timestamp value={h.first} />
          </span>
          <span>
            {t('Latest public trade')}: <Timestamp value={h.last} />
          </span>
        </>
      ) : (
        <span>
          {t('Requested range')}: <SpanText span={r.request.window} />
        </span>
      )}
      <span>
        {t('Latest valuation')}: <Timestamp value={last?.time} />
      </span>
    </div>
  );
}

function Settlement({ report: r }: { report: SimulationReport }) {
  const ui = useLocale();
  const { t, amount } = ui;
  const at = r.instrument.expires;
  // References hold the underlying index in quote units, not an option
  // premium or the cash-denominated change in the settlement wallet.
  const index = r.references.find((p) => p.time === at);
  const movement = r.result.account.find(
    (m) =>
      m.time === at && ['delivery', 'exercise', 'expired_otm', 'expired_flat'].includes(m.kind),
  );
  return (
    <Notice title={t('Contract settled locally')}>
      <div className="lab-times">
        {movement && <strong>{simulationEventName(movement.kind, ui)}</strong>}
        <Timestamp value={at} />
        <span>
          {t('Settlement index')}:{' '}
          <strong className="mono">
            {index && r.instrument.quote
              ? amount(index.price) + ' ' + r.instrument.quote
              : t('Not reported')}
          </strong>
        </span>
        <span>
          {t('Net settlement')}:{' '}
          <strong className="mono">
            {movement?.amount != null
              ? amount(movement.amount) + ' ' + r.header.currency
              : t('Not reported')}
          </strong>
        </span>
      </div>
    </Notice>
  );
}

function Charts({
  report: r,
  controls,
  initial,
  inspectOnOpen,
}: {
  report: SimulationReport;
  controls: Ref<TimelineControls>;
  initial?: TimelineView;
  inspectOnOpen?: true | string;
}) {
  const ui = useLocale();
  const { t } = ui;
  const { header: h, result, instrument: i } = r;
  const asset = priceUnit(i) ?? t('Not reported');
  const size = sizeUnit(i, ui) ?? t('Not reported');
  const metrics: Series[] = [
    { metric: 'price', label: t(h.feed === '1m' ? 'Closing price' : 'Price'), unit: asset },
    { metric: 'volume', label: t('Volume'), unit: size },
    { metric: 'equity', label: t('Equity'), unit: h.currency },
    { metric: 'pnl', label: t('Net P&L'), unit: h.currency },
    { metric: 'drawdownPct', label: t('Drawdown'), unit: '%' },
    { metric: 'position', label: t('Position'), unit: size, optional: true },
    { metric: 'realized', label: t('Realized P&L'), unit: h.currency, optional: true },
    { metric: 'fees', label: t('Cumulative fees'), unit: h.currency, optional: true },
  ];
  if (i.model === 'future')
    metrics.push({ metric: 'mark', label: t('Mark price'), unit: asset, optional: true });
  if (i.feeds.includes('funding'))
    metrics.push({ metric: 'funding', label: t('Net funding'), unit: h.currency, optional: true });
  return (
    <section className="sheet inset stack">
      <Timeline
        source={h.mode}
        title={h.key + ' · ' + feedName(h.feed, ui)}
        timeBase={t(
          h.feed === '1m'
            ? 'Availability time · UTC. Each bar is shown at its close.'
            : 'Event time · UTC. Fills use the matched observation.',
        )}
        points={result.curve}
        gaps={r.gaps}
        fills={result.fills}
        controls={controls}
        initial={initial}
        inspectOnOpen={inspectOnOpen}
        series={metrics}
      />
      <p className="hint">
        {t(
          'Net P&L includes fees and funding. Drawdown is the percentage below peak equity and increases downward.',
        )}
      </p>
    </section>
  );
}

function RepeatRun({ report: r }: { report: SimulationReport }) {
  const { t } = useLocale();
  const [review, show] = useState<MarketInstrument>();
  const [busy, prepare] = useState(false);
  const [failure, failed] = useState<unknown>();
  async function check() {
    prepare(true);
    failed(undefined);
    try {
      show(await fetchMarket(r.header.key));
    } catch (error) {
      failed(error);
    } finally {
      prepare(false);
    }
  }
  const launch = useLaunchSimulation();
  const router = useRouter();
  const blocked = useLaunchBlocked('backtest', r.request.window);
  const selector = r.header.strategy + '@' + r.header.hash;
  // Stored reports predating multiple script APIs were executed with API 1.
  const contract = r.request.contract ?? 1;
  return (
    <>
      <Button variant="outline" disabled={busy || blocked || launch.isPending} onClick={check}>
        <Repeat aria-hidden />
        {t('Repeat backtest')}
      </Button>
      <Failure error={failure} />
      {review && (
        <ConfirmDialog
          title={t('Repeat backtest')}
          action={t('Run backtest')}
          summary={r.header.key}
          destructive={false}
          blocked={
            review.model === 'quotes'
              ? t(
                  'This product has no local execution model. Select another instrument to simulate orders.',
                )
              : undefined
          }
          onClose={() => show(undefined)}
          onConfirm={(beforeSend) =>
            launch.mutateAsync({
              mode: 'backtest',
              beforeSend,
              payload: { ...r.request, selector, contract, observedAt: review.observedAt },
            })
          }
          onLateSuccess={retainTask}
          onSuccess={(job) => {
            show(undefined);
            router.push(runHref(job.id));
            acknowledgeTask(job);
          }}
        >
          <p>
            {t(
              'Reuses this strategy hash, time range, seed and parameters. Catalog terms, data coverage and the model version may have changed.',
            )}
          </p>
          <code>{resourceLabel(selector)}</code>
          <span>{t('Contract {version}', { version: contract })}</span>
          <p>{t('The previous run used {model}.', { model: r.modelVersion })}</p>
          <MarketObservation item={review} />
          {(review.observedAt !== r.instrument.observedAt ||
            review.model !== r.instrument.model) && (
            <Notice tone="warning">
              <p>
                {review.observedAt !== r.instrument.observedAt
                  ? t(
                      'The listing was refreshed since this run. Compare the terms before repeating.',
                    )
                  : t('Local simulation support has changed since this run.')}
              </p>
              <details>
                <summary>{t('Previous terms')}</summary>
                <pre>{JSON.stringify(r.instrument, null, 2)}</pre>
              </details>
              <details>
                <summary>{t('Current terms')}</summary>
                <pre>{JSON.stringify(review, null, 2)}</pre>
              </details>
            </Notice>
          )}
          <SpanText span={r.request.window} />
          <details>
            <summary>{t('Simulation inputs')}</summary>
            <pre>{JSON.stringify({ ...r.request, selector, contract }, null, 2)}</pre>
          </details>
        </ConfirmDialog>
      )}
    </>
  );
}

function LiveReport({
  report: r,
  stale,
  refresh,
}: {
  report: SimulationReport;
  stale: boolean;
  refresh: () => Promise<boolean>;
}) {
  const ui = useLocale();
  const { t, label } = ui;
  const h = r.header;
  const paper = h.mode === 'paper';
  const settling = paper && !h.finished && h.state === 'settling';
  const active = paper && !h.finished && h.state !== 'saving' && !settling;
  // The gateway accepts trades through last + maxAgeMs, but not at
  // expiry. A cached running response can outlive either boundary.
  const offered = active && h.state === 'running';
  const last = offered ? (h.last ?? 0) : 0;
  const until = Math.min(
    last + r.request.parameters.maxAgeMs + 1,
    r.instrument.expires || Infinity,
  );
  const expired = useExpired(last, until - last);
  const entry = offered && last > 0 && !stale && !expired;
  const displayed = offered && !entry ? 'stale' : h.state;
  const [tab, setTab] = useState('timeline');
  const [reviewOrders, openOrders] = useState(0);
  const chart = useRef<TimelineControls>(null);
  const [view, remember] = useState<TimelineView>();
  const [inspectOnOpen, requestFocus] = useState<true | string>();
  const [fillSearch, searchFills] = useState('');
  const [checkingOrders, setCheckingOrders] = useState(false);
  function switchTab(next: string, review = false) {
    if (chart.current) remember(chart.current.snapshot());
    requestFocus(undefined);
    setTab(next);
    openOrders((n) => (review ? n + 1 : 0));
  }
  function inspect(fill?: string) {
    if (tab === 'timeline') chart.current?.inspect();
    else {
      requestFocus(fill ?? true);
      setTab('timeline');
      openOrders(0);
    }
  }
  return (
    <>
      <section className="sheet run-sheet">
        <div className="lab-summary stack-sm">
          <div className="between lab-subject">
            <h2>
              <Link href={marketHref(h.key)}>{h.key}</Link>
            </h2>
            <div className="cluster">
              <TaskState state={displayed} />
              {r.result.curve.length > 0 && (
                <Button variant="link" size="sm" onClick={() => inspect()}>
                  <ChartLine aria-hidden />
                  {t('Inspect chart')}
                </Button>
              )}
            </div>
          </div>
          <div className="between lab-version">
            <span>
              <strong>{resourceLabel(h.strategy)}</strong> · {resourceLabel(h.tag)}{' '}
              <code>{shortHash(h.hash)}</code> · {feedName(h.feed, ui)}
            </span>
            <div className="cluster lab-actions">
              {h.state === 'saving' ? null : !h.finished ? (
                <StopTask
                  key={h.id}
                  task={{
                    id: h.id,
                    kind: h.mode,
                    state: h.state,
                    started: h.started,
                    window: r.request.window,
                  }}
                />
              ) : (
                !paper && <RepeatRun report={r} />
              )}
              <Button
                variant="outline"
                size="sm"
                onClick={() => downloadJSON(r, 'meltica-' + h.mode + '-' + h.id)}
              >
                <Download aria-hidden />
                {t('Export snapshot')}
              </Button>
            </div>
          </div>
          {active && h.feedState && (
            <div className="cluster hint" role="status">
              <span>{t('Public feed')}</span>
              <span>{stale ? t('Not reported') : feedPhase(h.feedState, ui)}</span>
            </div>
          )}
          <WindowSummary report={r} />
        </div>
        <Metrics report={r} />
      </section>
      {settling && (
        <Notice tone="warning" announce>
          {t(
            'Trading has ended. Waiting for the exchange settlement value. Stopping now leaves the simulation unsettled.',
          )}
        </Notice>
      )}
      {r.message && (
        <Notice
          tone={h.state === 'failed' ? 'danger' : 'warning'}
          title={t('Simulation message')}
          announce
        >
          {ui.problem(r.message)}
        </Notice>
      )}
      {r.result.halted === 'settled' ? (
        <Settlement report={r} />
      ) : r.result.halted ? (
        <Notice tone="warning">{label(r.result.halted)}</Notice>
      ) : null}
      <GapList gaps={r.gaps} quoteAge={paper ? r.request.parameters.maxAgeMs : undefined} />
      {paper && (
        <PaperDesk
          key={active ? 'active' : 'closed'}
          report={r}
          active={active}
          enabled={entry}
          onOrders={async () => {
            // Navigate on the operator's click. A late read may update
            // the ledger but must not undo their next tab or focus choice.
            switchTab('orders', true);
            setCheckingOrders(true);
            try {
              return await refresh();
            } finally {
              setCheckingOrders(false);
            }
          }}
        />
      )}
      <Tabs value={tab} onValueChange={switchTab}>
        <TabsList aria-label={t('Simulation report')}>
          <TabsTrigger value="timeline">{t('Timeline')}</TabsTrigger>
          <TabsTrigger value="orders">
            {t('Orders')} · {ui.amount(h.orders)}
          </TabsTrigger>
          <TabsTrigger value="fills">
            {t('Fills')} · {ui.amount(h.fills)}
          </TabsTrigger>
          <TabsTrigger value="account">{t('Account ledger')}</TabsTrigger>
          <TabsTrigger value="inputs">{t('Inputs and logs')}</TabsTrigger>
        </TabsList>
        <TabsContent value="timeline">
          <Charts controls={chart} report={r} initial={view} inspectOnOpen={inspectOnOpen} />
        </TabsContent>
        <TabsContent value="orders">
          <Orders
            key={reviewOrders}
            checking={checkingOrders}
            review={reviewOrders > 0}
            report={r}
            canCancel={entry}
          />
        </TabsContent>
        <TabsContent value="fills">
          <Fills report={r} search={fillSearch} onSearch={searchFills} onLocate={inspect} />
        </TabsContent>
        <TabsContent value="account">
          <Account report={r} />
        </TabsContent>
        <TabsContent value="inputs">
          <Trace report={r} />
        </TabsContent>
      </Tabs>
    </>
  );
}

function MissingJob({ id }: { id: string }) {
  const query = useMarketJobsQuery();
  const { label, problem, t } = useLocale();
  const job = query.data?.jobs.find((j) => j.id === id);
  if (!job) return null;
  return (
    <Notice
      tone={
        job.state === 'failed' ? 'danger' : job.state === 'save_unverified' ? 'warning' : 'info'
      }
      title={job.state === 'save_unverified' ? t('Save not confirmed') : label(job.state)}
    >
      {job.message && problem(job.message)}
    </Notice>
  );
}

export function Report({ id, back }: { id: string; back: string }) {
  const { t } = useLocale();
  const q = useSimulationQuery(id);
  const h = q.data?.header;
  const stale = useSnapshotStale(q, 15_000, queryKeys.simulation(id));
  return (
    <div className="page-main simulation-view">
      <Heading
        title={t(!h ? 'Simulation report' : h.mode === 'paper' ? 'Paper session' : 'Backtest')}
        subtitle={
          h ? (
            <div className="hint">
              {t('Local matching only')} · {t('Run ID')}: <code>{id}</code>
            </div>
          ) : (
            t('Local matching only. No account credentials or exchange orders.')
          )
        }
        back={[back, t('Simulations')]}
      >
        {!h?.finished && <Refresh queries={[q]} maxAge={15000} unverified={stale} />}
      </Heading>
      <TaskReceipts group="lab" />
      <QueryNotice query={q} label={t('Simulation report')} />
      {q.isError && <MissingJob id={id} />}
      {q.data && (
        <LiveReport
          report={q.data}
          stale={stale}
          refresh={async () => {
            if (q.fetchStatus === 'paused') return false;
            const result = await q.refetch();
            return result.isSuccess && result.fetchStatus === 'idle';
          }}
        />
      )}
    </div>
  );
}
