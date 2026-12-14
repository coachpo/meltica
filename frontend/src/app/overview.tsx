'use client';
import { useContextHold } from '@/components/context-status';
import { queryKeys } from '@/lib/hooks/query-keys';
import { useSnapshotStale } from '@/lib/hooks/use-clock';
import { useLocale } from '@/components/providers/locale-provider';

import { WorkspaceLink as Link } from '@/components/workspace-link';
import {
  ArrowRight,
  BookOpen,
  Cable,
  ChevronRight,
  FlaskConical,
  Plus,
  TriangleAlert,
} from 'lucide-react';
import { useInstancesQuery } from '@/lib/hooks/use-instances';
import { useProviderInventoryStale, useProvidersQuery } from '@/lib/hooks/use-providers';
import { haltCauses, haltTakesPriority } from '@/lib/halt-status';
import { useRiskLimitsQuery, useRiskStale } from '@/lib/hooks/use-risk';
import { connectionHref, instanceHref, shortHash, resourceLabel } from '@/lib/display';
import type { ContextStatus, InstanceSummary, Provider, RiskSnapshot } from '@/lib/types';
import { Heading, QueryProblem, Refresh, Timestamp } from '@/components/feedback';
import {
  ProviderAccess,
  Status,
  SelectorLabel,
  ConnectionState,
  InstanceState,
  RiskStatus,
  TradingMode,
} from '@/components/states';
import { Button } from '@/components/ui/button';
import { Facts } from '@/components/records';
import { useMarketJobsQuery } from '@/lib/hooks/use-markets';
import { TaskList, useTaskInspector } from '@/components/market/tasks';

function Reading() {
  const { t } = useLocale();
  return (
    <span className="overview-reading">
      <span className="sr-only">{t('Checking…')}</span>
    </span>
  );
}

// Expose the two operational decisions even when the wider worklists
// stack below the fold. A missing risk response is never a zero count.
function OrderFlow({ snapshot, pending }: { snapshot?: RiskSnapshot; pending: boolean }) {
  const { t, amount } = useLocale();
  return (
    <div className="overview-flow" aria-busy={pending}>
      <Link href="/risk">
        <span>{t('Order gate')}</span>
        {pending ? <Reading /> : <RiskStatus state={snapshot?.state} />}
        <ChevronRight aria-hidden />
      </Link>
      <Link href="/orders">
        <span>{t('Open reservations')}</span>
        <strong className="mono">
          {snapshot ? amount(snapshot.state.reservations) : pending ? <Reading /> : t('Unknown')}
        </strong>
        <ChevronRight aria-hidden />
      </Link>
    </div>
  );
}

function OverviewPending({
  label,
  section,
}: {
  label: string;
  section: 'instances' | 'connections' | 'risk';
}) {
  const { t } = useLocale();
  return (
    <section
      className="sheet overview-loading"
      data-section={section}
      aria-label={label}
      aria-busy="true"
    >
      <div className="section-head inset">
        <h2>{label}</h2>
        <span className="hint">{t('Checking…')}</span>
      </div>
      <div aria-hidden className="divide">
        {[0, 1].map((n) => (
          <div key={n} className="overview-placeholder">
            <span className="skeleton" />
            <span className="skeleton" />
          </div>
        ))}
      </div>
    </section>
  );
}

function Metric({
  term,
  value,
  detail,
  pending,
}: {
  term: string;
  value?: number;
  detail?: string;
  pending: boolean;
}) {
  const { t, amount } = useLocale();
  return (
    <div>
      <dt>{term}</dt>
      <dd aria-busy={pending}>
        <span className="measure-value">
          {value !== undefined ? amount(value) : pending ? <Reading /> : t('Unknown')}
        </span>
        <span>
          {detail ??
            (pending ? <span className="overview-reading" aria-hidden /> : t('Not reported'))}
        </span>
      </dd>
    </div>
  );
}

function RunSummary({
  instances,
  providers,
  waitingInstances,
  waitingProviders,
}: {
  instances?: InstanceSummary[];
  providers?: Provider[];
  waitingInstances: boolean;
  waitingProviders: boolean;
}) {
  const { t } = useLocale();

  const running = instances?.filter((item) => item.running);
  const started = providers?.filter((item) => item.running);
  const live = running?.filter((item) => !item.dryRun);
  const symbols = instances && new Set(instances.flatMap((item) => item.aggregatedSymbols));
  return (
    <dl className="overview-metrics">
      <Metric
        term={t('Running instances')}
        pending={waitingInstances}
        value={running?.length}
        detail={
          running && instances
            ? t('{count} stopped', { count: instances.length - running.length })
            : undefined
        }
      />
      <Metric
        term={t('Running in live mode')}
        pending={waitingInstances}
        value={live?.length}
        detail={
          live && running
            ? t('Dry run: {count}', { count: running.length - live.length })
            : undefined
        }
      />
      <Metric
        term={t('Running connections')}
        pending={waitingProviders}
        value={started?.length}
        detail={providers ? t('{count} configured', { count: providers.length }) : undefined}
      />
      <Metric
        term={t('Assigned symbols')}
        pending={waitingInstances}
        value={symbols?.size}
        detail={t('Each symbol name counted once')}
      />
    </dl>
  );
}

type Issue = { key: string; title: string; description: string; href: string };
function issues(
  t: import('@/lib/locale').Presentation['t'],
  label: import('@/lib/locale').Presentation['label'],
  hold: ContextStatus | undefined,
  instances?: InstanceSummary[],
  providers?: Provider[],
  risk?: RiskSnapshot,
): Issue[] {
  const result: Issue[] = [];
  const cause = risk?.state.cause;
  if (cause && cause !== 'active' && cause !== 'projecting') {
    const { title, guidance } = haltCauses[cause];
    result.push({ key: 'halt', title: t(title), description: t(guidance), href: '/risk' });
  }
  if (risk?.state.pendingProjections) {
    const ledger = t('Reconcile {count} pending ledger updates.', {
      count: risk.state.pendingProjections,
    });
    result.push({
      key: 'projections',
      title: t(haltCauses.projecting.title),
      description:
        cause === 'projecting' ? ledger + ' ' + t(haltCauses.projecting.guidance) : ledger,
      href: '/risk#reconcile',
    });
  }
  if (risk?.state.unconfirmed)
    result.push({
      key: 'reserved',
      title: t('{count} orders awaiting confirmation', { count: risk.state.unconfirmed }),
      description: t('Review open orders by account. Do not resubmit an unconfirmed order.'),
      href: '/orders',
    });
  function pendingStop(name: string, kind: 'instance' | 'provider') {
    const unknown =
      kind === 'instance'
        ? hold?.uncertainInstances?.includes(name)
        : hold?.uncertainProviders?.includes(name);
    result.push({
      key: kind + '-stop:' + name,
      title: t(unknown ? 'Verify storage for {name}' : 'Retry stopping {name}', {
        name: resourceLabel(name),
      }),
      description: t(
        unknown
          ? 'The restart intent was not verified. Check the stored configuration before restarting the gateway.'
          : 'The runtime has stopped, but cleanup or storage failed. Retry stop before starting again.',
      ),
      href: kind === 'instance' ? instanceHref(name) : connectionHref(name),
    });
  }
  for (const instance of instances ?? [])
    if (instance.pendingStop) pendingStop(instance.id, 'instance');
  const available = new Map(providers?.map((p) => [p.name, p]));
  for (const p of providers ?? []) {
    if (p.pendingStop) pendingStop(p.name, 'provider');
    if (
      p.running &&
      !p.executionReady &&
      instances?.some((i) => i.running && !i.dryRun && i.providers.includes(p.name))
    )
      result.push({
        key: 'stream:' + p.name,
        title: t('No execution reports for {name}', { name: resourceLabel(p.name) }),
        description: t(
          'Verify private subscriptions and credentials. Public quotes do not establish trading readiness.',
        ),
        href: connectionHref(p.name),
      });
    if (p.status === 'failed')
      result.push({
        key: 'provider:' + p.name,
        title: t('{name} failed to start', { name: resourceLabel(p.name) }),
        description: p.startupError
          ? label(p.startupError)
          : t('Review provider settings before restarting.'),
        href: connectionHref(p.name),
      });
  }
  if (providers)
    for (const item of instances ?? []) {
      const offline = item.providers.filter((p) => !available.get(p)?.running);
      if (offline.length && item.running)
        result.push({
          key: 'instance:' + item.id,
          title: t('{name} has unavailable providers', { name: resourceLabel(item.id) }),
          description: t('Check {names}.', { names: offline.map(resourceLabel).join(', ') }),
          href: instanceHref(item.id),
        });
    }
  return result;
}

function ActionQueue({ items }: { items: Issue[] }) {
  const { t } = useLocale();
  if (!items.length) return null;
  return (
    <section className="sheet">
      <div className="inset cluster warning">
        <TriangleAlert aria-hidden />
        <h2>{t('Needs attention ({count})', { count: items.length })}</h2>
      </div>
      <ul className="divide">
        {items.map((issue) => (
          <li key={issue.key}>
            <Link href={issue.href} className="interactive-row">
              <div>
                <strong>{issue.title}</strong>
                <p className="hint">{issue.description}</p>
              </div>
              <ChevronRight aria-hidden />
            </Link>
          </li>
        ))}
      </ul>
    </section>
  );
}

function Setup({ connected }: { connected?: boolean }) {
  const { t } = useLocale();

  return (
    <div className="setup">
      <div className="stack-sm">
        <h2>{t('No strategy instances')}</h2>
        <p className="muted measure">
          {t(
            'Connect a market, choose a revision and assign its symbols. New instances start stopped.',
          )}
        </p>
      </div>
      <ol className="divide">
        <li>
          <Link href="/connections" className="interactive-row">
            <Cable aria-hidden />
            <span>{connected === false ? t('Set up a provider') : t('Review providers')}</span>
            <ChevronRight aria-hidden />
          </Link>
        </li>
        <li>
          <Link href="/library" className="interactive-row">
            <BookOpen aria-hidden />
            <span>{t('Choose a strategy module')}</span>
            <ChevronRight aria-hidden />
          </Link>
        </li>
        <li>
          <Link href="/instances?create=1" className="interactive-row">
            <Plus aria-hidden />
            <span>{t('Create an instance')}</span>
            <ChevronRight aria-hidden />
          </Link>
        </li>
      </ol>
      <Link href="/markets" className="interactive-row start-research">
        <FlaskConical aria-hidden />
        <span className="stack-sm">
          <strong>{t('Research without an exchange account')}</strong>
          <span className="hint">
            {t('Find a public market to collect data, run a backtest or start a paper session.')}
          </span>
        </span>
        <ChevronRight aria-hidden />
      </Link>
    </div>
  );
}

function RuntimeList({ items, stale }: { items: InstanceSummary[]; stale: boolean }) {
  const { t } = useLocale();

  const ordered = [...items].sort(
    (a, b) => Number(b.running) - Number(a.running) || Number(a.dryRun) - Number(b.dryRun),
  );
  return (
    <section className="sheet">
      <div className="section-head inset">
        <h2>{t('Strategy instances')}</h2>
        {!stale && <span className="hint">{t('{count} registered', { count: items.length })}</span>}
      </div>
      <ul className="divide">
        {ordered.slice(0, 6).map((item) => (
          <li key={item.id}>
            <Link href={instanceHref(item.id)} className="interactive-row">
              <div className="stack-sm">
                <div className="between">
                  <strong>{resourceLabel(item.id)}</strong>
                  {stale ? (
                    <Status tone="warn">{t('Unknown')}</Status>
                  ) : (
                    <span className="cluster">
                      <TradingMode dryRun={item.dryRun} />
                      <InstanceState running={item.running} pendingStop={item.pendingStop} />
                    </span>
                  )}
                </div>
                <div className="cluster hint">
                  <SelectorLabel item={item} />
                  <ArrowRight aria-label={t('pinned to')} />
                  <code title={item.strategyHash}>{shortHash(item.strategyHash)}</code>
                  <span>{item.providers.map(resourceLabel).join(', ')}</span>
                </div>
              </div>
              <ChevronRight aria-hidden />
            </Link>
          </li>
        ))}
      </ul>
      {items.length > 6 && (
        <Link className="interactive-row" href="/instances">
          <span>
            {stale ? t('View instances') : t('See all {count} instances', { count: items.length })}
          </span>
          <ChevronRight aria-hidden />
        </Link>
      )}
    </section>
  );
}

function Connections({ items, stale }: { items: Provider[]; stale: boolean }) {
  const { t } = useLocale();

  const priority = { failed: 0, starting: 1, running: 2, pending: 3, stopped: 4 };
  const ordered = [...items].sort((a, b) => priority[a.status] - priority[b.status]);
  const dependencies = new Set(items.flatMap((item) => item.dependentInstances ?? []));
  return (
    <section className="sheet">
      <div className="section-head inset">
        <h2>{t('Connections')}</h2>
        <Link href="/connections">{t('Manage connections')}</Link>
      </div>
      {items.length ? (
        <>
          <ul className="divide">
            {ordered.slice(0, 6).map((item) => (
              <li key={item.name} className="connection-row">
                <div className="between">
                  <Link href={connectionHref(item.name)}>{resourceLabel(item.name)}</Link>
                  {stale ? (
                    <Status tone="warn">{t('Unknown')}</Status>
                  ) : (
                    <ConnectionState state={item.status} pendingStop={item.pendingStop} />
                  )}
                </div>
                <div className="between hint">
                  <span>
                    {item.identifier}
                    {!stale && (
                      <>
                        {' '}
                        · <ProviderAccess provider={item} /> ·{' '}
                        {item.running
                          ? t('{count} instruments', { count: item.instrumentCount })
                          : t('Catalog offline')}
                      </>
                    )}{' '}
                    ·{' '}
                    {t('{count} dependent instances', { count: item.dependentInstanceCount ?? 0 })}
                  </span>
                  <Link
                    href={connectionHref(item.name, 'balances')}
                    aria-label={t('Balance history: {name}', { name: resourceLabel(item.name) })}
                  >
                    {t('Balance history')}
                  </Link>
                </div>
              </li>
            ))}
          </ul>
          <p className="hint overview-foot">
            {stale
              ? t('Connection status not verified.')
              : t(
                  'Instruments on running connections: {count} · Dependent instances: {dependent}',
                  {
                    count: items.reduce((sum, p) => sum + (p.running ? p.instrumentCount : 0), 0),
                    dependent: dependencies.size,
                  },
                )}
          </p>
        </>
      ) : (
        <p className="muted overview-foot">
          {t(stale ? 'Connection status not verified.' : 'No providers configured.')}
        </p>
      )}
    </section>
  );
}

function LastCheck({ time }: { time: number }) {
  const { t } = useLocale();
  return (
    <p className="warning text-sm">
      {t('Last check only')} · <Timestamp value={time} />
    </p>
  );
}

function OrderChecks({ snapshot, previous }: { snapshot: RiskSnapshot; previous?: number }) {
  const { t, amount } = useLocale();

  const { limits, state } = snapshot;
  return (
    <section className="sheet inset stack order-checks">
      <h2>{t('Order checks')}</h2>
      {previous !== undefined && <LastCheck time={previous} />}
      <Facts
        rows={[
          [t('Awaiting confirmation'), amount(state.unconfirmed)],
          [t('Pending ledger updates'), amount(state.pendingProjections)],
          [t('Recorded breaches'), amount(state.breachCount)],
        ]}
      />
      {state.cooldownUntil && (
        <p className="hint">
          {t('Cooldown ends')} <Timestamp value={state.cooldownUntil} />
        </p>
      )}
      <div className="stack-sm">
        <h3>{t('Configured limits')}</h3>
        <Facts
          rows={[
            [t('Automatic halt rule'), limits.killSwitchEnabled ? t('Enabled') : t('Disabled')],
            [
              t('Breach threshold'),
              limits.killSwitchEnabled && limits.maxRiskBreaches
                ? amount(limits.maxRiskBreaches)
                : t('Off'),
            ],
            [
              t('Circuit breaker'),
              limits.circuitBreaker.enabled ? (
                <span key="breaker">
                  {t('Enabled')}
                  {haltTakesPriority(limits) && (
                    <span className="hint block">{t('Halt takes priority')}</span>
                  )}
                </span>
              ) : (
                t('Disabled')
              ),
            ],
            [
              t('Notional limit'),
              <span key="notional">
                <span className="mono">{amount(limits.maxNotionalValue)}</span>
                <span className="hint block">{t('Native quote units · no conversion')}</span>
              </span>,
            ],
          ]}
        />
      </div>
      <Link className="direct-link" href="/risk">
        {t('Review risk limits')}
      </Link>
    </section>
  );
}

export function Overview() {
  const { t, label } = useLocale();
  const hold = useContextHold();

  const instances = useInstancesQuery();
  const providers = useProvidersQuery();
  const risk = useRiskLimitsQuery();
  const work = useMarketJobsQuery();
  const task = useTaskInspector(work);
  const active = work.data?.jobs.filter((j) => !j.finished);
  const instancesStale = useSnapshotStale(instances, 30_000, queryKeys.instances());
  const providersStale = useProviderInventoryStale(providers);
  const riskStale = useRiskStale(risk);
  const workStale = useSnapshotStale(work, 30_000, queryKeys.jobs());
  const currentInstances = instancesStale ? undefined : instances.data;
  const currentProviders = providersStale ? undefined : providers.data?.rows;
  const currentLimits = riskStale ? undefined : risk.data;
  const events = issues(t, label, hold, currentInstances, currentProviders, currentLimits);
  const sources = [instances, providers, risk, work];
  const incomplete = instancesStale || providersStale || riskStale || workStale;
  return (
    <div className="page-main">
      <Heading title={t('Strategy operations')}>
        <Refresh queries={sources} maxAge={30_000} unverified={incomplete} />
        <Button asChild>
          <Link href="/instances">
            {t('View instances')}
            <ArrowRight aria-hidden />
          </Link>
        </Button>
      </Heading>
      {incomplete && (
        <p role="status" className="warning">
          {t('Partial snapshot. Check the warnings below before acting.')}
        </p>
      )}
      <section className="sheet" aria-label={t('Strategy operations')}>
        <OrderFlow
          snapshot={currentLimits}
          pending={risk.isPending && risk.fetchStatus !== 'paused'}
        />
        <RunSummary
          instances={currentInstances}
          providers={currentProviders}
          waitingInstances={instances.isPending && instances.fetchStatus !== 'paused'}
          waitingProviders={providers.isPending && providers.fetchStatus !== 'paused'}
        />
      </section>
      <ActionQueue items={events} />
      <div className="split">
        <div className="stack-lg">
          <QueryProblem query={instances} label={t('Instances')} />
          {instances.isPending && instances.fetchStatus !== 'paused' && (
            <OverviewPending label={t('Strategy instances')} section="instances" />
          )}
          {instancesStale && instances.data && <LastCheck time={instances.dataUpdatedAt} />}
          {instances.data &&
            (instances.data.length ? (
              <RuntimeList items={instances.data} stale={instancesStale} />
            ) : instancesStale ? (
              <p className="hint">{t('Instance status not verified.')}</p>
            ) : (
              <Setup connected={currentProviders && currentProviders.length > 0} />
            ))}
          <QueryProblem query={providers} label={t('Providers')} />
          {providers.isPending && providers.fetchStatus !== 'paused' && (
            <OverviewPending label={t('Connections')} section="connections" />
          )}
          {providersStale &&
            providers.data &&
            (providers.data.rows.length > 0 || instances.data?.length !== 0) && (
              <LastCheck time={providers.dataUpdatedAt} />
            )}
          {providers.data && (providers.data.rows.length > 0 || instances.data?.length !== 0) && (
            <Connections items={providers.data.rows} stale={providersStale} />
          )}
        </div>
        <div className="stack">
          <QueryProblem query={risk} label={t('Risk limits')} />
          {risk.isPending && risk.fetchStatus !== 'paused' && (
            <OverviewPending label={t('Order checks')} section="risk" />
          )}
          {risk.data && (
            <OrderChecks
              snapshot={risk.data}
              previous={riskStale ? risk.dataUpdatedAt : undefined}
            />
          )}
        </div>
      </div>
      <QueryProblem query={work} label={t('Research tasks')} />
      {active && active.length > 0 && (
        <section className="sheet">
          <div className="inset">
            <h2>{t('Research tasks')}</h2>
            {workStale && <LastCheck time={work.dataUpdatedAt} />}
            <p className="hint">
              {t('Local activity only. Not connected to exchange order routing.')}
            </p>
          </div>
          <TaskList jobs={active} inspect={task.inspect} />
        </section>
      )}
      {task.dialog}
    </div>
  );
}
