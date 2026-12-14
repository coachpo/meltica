'use client';
import { useContextHold } from '@/components/context-status';
import { selection } from '@/lib/instance-definition';
import { queryKeys } from '@/lib/hooks/query-keys';
import { useSnapshotStale } from '@/lib/hooks/use-clock';
import { useControlReview } from '@/lib/hooks/use-control-review';
import { useLocale } from '@/components/providers/locale-provider';

import { useState, useSyncExternalStore, useRef, useLayoutEffect, useCallback } from 'react';
import { fetchInstance } from '@/lib/api/instances';
import { fetchRiskLimits } from '@/lib/api/risk';
import { fetchProviders } from '@/lib/api/providers';
import { useRouter, useSearchParams } from 'next/navigation';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { Pencil, Play, Plus, Square, Trash2 } from 'lucide-react';
import {
  useDeleteInstanceMutation,
  useInstanceQuery,
  useInstancesQuery,
  useStartInstanceMutation,
  useStopInstanceMutation,
} from '@/lib/hooks/use-instances';
import { useProviderInventoryStale, useProvidersQuery } from '@/lib/hooks/use-providers';
import { useStrategyModuleQuery } from '@/lib/hooks/use-strategies';
import type {
  InstanceSummary,
  InstanceSnapshotResponse,
  Provider,
  RiskSnapshot,
} from '@/lib/types';
import {
  connectionHref,
  instanceHref,
  originOrdersHref,
  shortHash,
  usageHref,
  resourceLabel,
} from '@/lib/display';
import {
  Heading,
  CopyButton,
  Empty,
  Notice,
  Digest,
  QueryProblem,
  QueryNotice,
  Refresh,
  Timestamp,
} from '@/components/feedback';
import {
  ProviderVersions,
  SelectorLabel,
  InstanceState,
  RiskStatus,
  TradingMode,
  ConnectionState,
} from '@/components/states';
import { Button } from '@/components/ui/button';
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs';
import { Facts, Records } from '@/components/records';
import { Filters, SelectField } from '@/components/fields';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { CodeViewer } from '@/components/code';
import { Orders, Executions, AccountBalances } from './activity';
import { InstanceEditor, SavedInstanceDraft } from './editor';
import {
  formatInstanceSpec,
  persistedDraft,
  draftKey,
  draftSnapshot,
  instanceVersion,
} from './spec-utils';

const runtimeAge = 15_000;

type Task = 'start' | 'stop' | 'delete';
type Action = { task: Task; id: string; originId: string };

function RuntimeAction({
  action,
  close,
  removed,
}: {
  action: Action;
  close: () => void;
  removed: () => void;
}) {
  const { t } = useLocale();

  const { id, task } = action;
  const approval = useControlReview(async () => {
    const item = await fetchInstance(id);
    if (item.originId !== action.originId)
      throw new Error('This name now belongs to a different instance.');
    if (task !== 'start') return { item };
    const [providers, risk] = await Promise.all([fetchProviders(), fetchRiskLimits()]);
    return { item, basis: { providers, risk } };
  });
  const { item, basis } = approval.data?.input ?? {};
  const start = useStartInstanceMutation();
  const stop = useStopInstanceMutation();
  const remove = useDeleteInstanceMutation();
  const labels = {
    start: 'Start instance',
    stop: 'Stop instance',
    delete: 'Delete instance',
  } as const;
  const stillCurrent = (latest: Provider[], controls: RiskSnapshot) =>
    !!basis &&
    !!item &&
    item.providers.every((name) => {
      const initial = basis.providers.find((p) => p.name === name);
      const current = latest.find((p) => p.name === name);
      return (
        !!initial &&
        !!current &&
        current.revision === initial.revision &&
        current.running === initial.running &&
        current.executionReady === initial.executionReady
      );
    }) &&
    controls.state.revision === basis.risk.state.revision &&
    controls.state.halted === basis.risk.state.halted &&
    JSON.stringify(controls.limits) === JSON.stringify(basis.risk.limits);
  const unavailable =
    item?.providers.filter(
      (name) => !basis?.providers.find((p) => p.name === name)?.executionReady,
    ) ?? [];
  const dryRun = item?.strategy.config.dry_run !== false;
  const missing = item?.providers.filter(
    (name) => !basis?.providers.some((p) => p.name === name && p.running),
  );
  const blocked = !item
    ? t(approval.isPending ? 'Reading instances…' : 'Cannot verify the current instance.')
    : item.pendingStop && task !== 'stop'
      ? t(
          'The runtime has stopped, but cleanup or storage failed. Retry stop before starting again.',
        )
      : task === 'start' && item.running
        ? t('This instance is already running.')
        : task === 'start' && missing?.length
          ? t('Start these providers first: {providers}', {
              providers: missing.map(resourceLabel).join(', '),
            })
          : task === 'stop' && !item.running && !item.pendingStop
            ? t('This instance is already stopped.')
            : undefined;
  const actionLabel = t(item?.pendingStop && task === 'stop' ? 'Retry stop' : labels[task]);
  return (
    <ConfirmDialog
      configWrite={task !== 'stop'}
      size={task === 'start' ? 'default' : 'compact'}
      title={actionLabel}
      expireOnFailure
      action={actionLabel}
      summary={resourceLabel(id)}
      destructive={task === 'delete' || !dryRun}
      blocked={blocked}
      onClose={close}
      onConfirm={async (beforeSend) => {
        const revision = approval.data!.revision;
        const snapshot = await fetchInstance(id);
        beforeSend();
        if (!item || instanceVersion(snapshot) !== instanceVersion(item)) {
          throw new Error(t('Instance state changed. Check the target again.'));
        }
        if (task === 'start') {
          const [latest, controls] = await Promise.all([fetchProviders(), fetchRiskLimits()]);
          if (
            !snapshot.providers.every((name) => latest.some((p) => p.name === name && p.running)) ||
            !stillCurrent(latest, controls)
          )
            throw new Error(t('Check connection and risk status before starting.'));
        }
        beforeSend();
        return { start, stop, delete: remove }[task].mutateAsync({
          input: id,
          revision,
          beforeSend,
        });
      }}
      onSuccess={task === 'delete' ? removed : close}
    >
      <QueryNotice query={approval} label={t('Instance')} />
      {item && (
        <>
          <div className="cluster">
            <TradingMode dryRun={dryRun} />
            <InstanceState running={item.running} pendingStop={item.pendingStop} />
          </div>
          <p className="mono">
            {selection(item.strategy)} · {shortHash(item.strategy.hash!)}
          </p>
          <p className="hint">
            {t('Origin ID')}: <code>{item.originId}</code>
          </p>
          <Facts
            rows={Object.entries(item.scope).map(([name, value]) => [
              resourceLabel(name),
              value.symbols.join(', '),
            ])}
          />
          {task === 'delete' && item.openOrders > 0 && (
            <Notice tone="warning">
              {t(
                '{count} orders are still open or unconfirmed. They stay with their original definition after removal or replacement. No orders will be canceled.',
                { count: item.openOrders },
              )}
            </Notice>
          )}
          {task === 'start' ? (
            <>
              <RiskStatus state={basis?.risk.state} />
              {basis && (
                <ProviderVersions
                  providers={basis.providers.filter((p) => item.providers.includes(p.name))}
                />
              )}

              {!dryRun && unavailable.length > 0 && (
                <Notice tone="warning">
                  {t(
                    'The execution stream is not ready for {names}. Live requests will be rejected until it is ready.',
                    { names: unavailable.map(resourceLabel).join(', ') },
                  )}
                </Notice>
              )}
              {dryRun ? (
                <p>
                  {t(
                    'Order intent will be logged. The gateway will not submit orders or simulate fills.',
                  )}
                </p>
              ) : (
                <Notice tone="danger">
                  {t(
                    'This strategy can submit real orders using provider credentials, including after a temporary halt clears.',
                  )}
                </Notice>
              )}
            </>
          ) : (
            <p>
              {task === 'delete'
                ? t('Stop this instance and remove its definition.')
                : t('Stop this strategy from handling new market events.')}{' '}
              {t('This does not cancel open orders.')}
            </p>
          )}
        </>
      )}
    </ConfirmDialog>
  );
}

function RunAction({
  id,
  originId,
  running,
  pending,
  choose,
  stale,
  blocked,
}: {
  id: string;
  originId: string;
  running: boolean;
  pending: boolean;
  choose: (value: Action) => void;
  stale: boolean;
  blocked: boolean;
}) {
  const { t } = useLocale();
  const hold = useContextHold();
  const stopping = running || pending;
  // A slow poll must not remove the stop path. Its review fetches the
  // current definition before any action can be confirmed.
  const locked = !!hold && (!stopping || (!!hold.uncertainInstances?.includes(id) && !running));
  return (
    <Button
      variant="outline"
      aria-haspopup="dialog"
      size="sm"
      disabled={blocked || locked || (stale && !stopping)}
      aria-label={
        pending
          ? t(locked ? 'Verify storage for {name}' : 'Retry stopping {name}', {
              name: resourceLabel(id),
            })
          : t(running ? 'Stop instance {id}' : 'Start instance {id}', { id: resourceLabel(id) })
      }
      onClick={() => choose({ id, originId, task: stopping ? 'stop' : 'start' })}
    >
      {stopping ? <Square aria-hidden /> : <Play aria-hidden />}
      {pending ? t(locked ? 'Check storage' : 'Retry stop') : running ? t('Stop') : t('Start')}
    </Button>
  );
}

function List({
  items,
  choose,
  stale,
  blocked,
}: {
  items: InstanceSummary[];
  blocked: boolean;
  choose: (value: Action) => void;
  stale: boolean;
}) {
  const { t } = useLocale();

  const [filter, search] = useState('');
  const [state, setState] = useState('');
  const [mode, setMode] = useState('');
  const q = filter.trim().toLowerCase();
  const rows = items.filter(
    (item) =>
      [
        item.id,
        item.strategySelector,
        item.strategyHash,
        ...item.providers,
        ...item.aggregatedSymbols,
      ].some((value) => value.toLowerCase().includes(q)) &&
      (!state || item.running === (state === 'running')) &&
      (!mode || item.dryRun === (mode === 'dry')),
  );
  if (!items.length && stale) return <p className="hint">{t('Instance status not verified.')}</p>;
  if (!items.length)
    return (
      <section className="sheet">
        <Empty title={t('No instances yet')}>
          <p>
            {t(
              'Assign a strategy revision to provider symbols. Start with a dry run to inspect its behavior before enabling live orders.',
            )}
          </p>
          <div className="cluster">
            <Link href="/library">{t('Choose a strategy')}</Link>
            <Link href="/connections">{t('Check providers')}</Link>
          </div>
        </Empty>
      </section>
    );
  return (
    <section className="sheet">
      <div className="inset stack">
        <Filters search={filter} change={search} label={t('ID, strategy, symbol or provider')}>
          <SelectField
            label={t('State')}
            value={state}
            onChange={(event) => setState(event.target.value)}
          >
            <option value="">{t('All states')}</option>
            <option value="running">{t('Running')}</option>
            <option value="stopped">{t('Stopped')}</option>
          </SelectField>
          <SelectField
            label={t('Order mode')}
            value={mode}
            onChange={(event) => setMode(event.target.value)}
          >
            <option value="">{t('All modes')}</option>
            <option value="dry">{t('Dry run')}</option>
            <option value="live">{t('Live orders')}</option>
          </SelectField>
          <Button
            variant="outline"
            onClick={() => {
              search('');
              setState('');
              setMode('');
            }}
          >
            {t('Reset filters')}
          </Button>
        </Filters>
        <p className="hint" role="status">
          {stale
            ? t('Filters and sorting use the last response. Refresh to check current status.')
            : t('{visible} of {total} instances · {running} running', {
                visible: rows.length,
                total: items.length,
                running: rows.filter((i) => i.running).length,
              })}
        </p>
      </div>
      <Records
        key={JSON.stringify([q, state, mode])}
        label={t('Strategy instances')}
        items={rows}
        pageSize={25}
        empty={
          <Empty title={t(stale ? 'Instance status not verified.' : 'No matching instances')} />
        }
        identify={(item) => item.id}
        columns={[
          {
            title: t('Instance'),
            width: '22%',
            sort: (item) => item.id,
            cell: (item) => (
              <div className="stack-sm items-start">
                <Link href={instanceHref(item.id)}>{resourceLabel(item.id)}</Link>
                <TradingMode dryRun={stale ? undefined : item.dryRun} />
              </div>
            ),
          },
          {
            title: t('Revision'),
            sort: (item) => item.strategySelector,
            cell: (item) => (
              <div className="stack-sm">
                <SelectorLabel item={item} />
                <Link
                  title={item.strategyHash}
                  className="mono"
                  href={usageHref(item.strategyIdentifier, item.strategyHash)}
                >
                  {shortHash(item.strategyHash)}
                </Link>
              </div>
            ),
          },
          {
            title: t('Scope'),
            cell: (item) => (
              <div>
                <p>{item.providers.map(resourceLabel).join(', ')}</p>
                <span className="hint">
                  {item.aggregatedSymbols.slice(0, 3).join(', ')}
                  {item.aggregatedSymbols.length > 3
                    ? ' +' + (item.aggregatedSymbols.length - 3)
                    : ''}
                </span>
              </div>
            ),
          },
          {
            title: t('State'),
            width: '15%',
            sort: (item) => Number(item.running),
            cell: (item) => (
              <InstanceState
                running={stale ? undefined : item.running}
                pendingStop={item.pendingStop}
              />
            ),
          },
          {
            title: t('Actions'),
            width: '23%',
            cell: (item) => (
              <div className="cluster">
                <RunAction
                  id={item.id}
                  originId={item.originId}
                  running={item.running}
                  pending={item.pendingStop}
                  choose={choose}
                  stale={stale}
                  blocked={blocked}
                />
                <Link
                  className="inline-flex items-center min-h-12"
                  href={instanceHref(item.id, { tab: 'orders' })}
                >
                  {t('Orders')}
                </Link>
                {stale && (
                  <Link
                    className="inline-flex min-h-12 items-center"
                    href={originOrdersHref(item.originId)}
                  >
                    {t('Orders from this definition')}
                  </Link>
                )}
              </div>
            ),
          },
        ]}
      />
    </section>
  );
}

function Definition({ item, previous }: { item: InstanceSnapshotResponse; previous: boolean }) {
  const { t } = useLocale();

  const providers = useProvidersQuery();
  const stale = useProviderInventoryStale(providers);
  const revision = useStrategyModuleQuery(item.strategy.identifier, true);
  const oldRevision = useSnapshotStale(
    revision,
    runtimeAge,
    queryKeys.strategyModule(item.strategy.identifier),
  );
  const { strategy, usage } = item;
  const hash = strategy.hash!;
  const selector = selection(strategy);
  const latest = revision.data?.selectedRevisionHash;
  const resolved = selector.includes('@')
    ? hash
    : revision.data?.tagAliases[selector.split(':')[1] || 'latest'];
  return (
    <div className="stack-lg">
      <div className="split">
        <section className="sheet inset stack">
          <div className="between">
            <h2>{t(previous ? 'Last checked revision' : 'Revision in use')}</h2>
            <Refresh
              queries={[revision]}
              label={t('Refresh loaded revision')}
              unverified={oldRevision}
              maxAge={runtimeAge}
            />
          </div>
          <QueryProblem query={revision} label={t('Strategy module')} />
          {!previous && !oldRevision && revision.data && !resolved && (
            <Notice tone="warning">
              {t('This selector no longer resolves. Refreshing can stop this instance.')}
            </Notice>
          )}
          {!previous && !oldRevision && resolved && hash !== resolved && (
            <Notice tone="warning">
              {t(
                'The selector now points to a different revision. Starting uses the saved pin until refresh.',
              )}
            </Notice>
          )}
          <Facts
            rows={[
              [t('Selector'), <code key="selector">{resourceLabel(selector)}</code>],
              [t('Version'), strategy.tag],
              [t('Saved hash'), <Digest key="current" value={hash} full />],
              [
                t('Loaded latest'),
                oldRevision ? (
                  t('Unknown')
                ) : latest ? (
                  <Digest key="latest" value={latest} />
                ) : revision.isPending ? (
                  t('Checking…')
                ) : undefined,
              ],
              [t('Running on this hash'), previous ? t('Unknown') : usage?.count],
              [t('First used'), <Timestamp key="first" value={usage?.firstSeen} />],
              [t('Last change'), <Timestamp key="last" value={usage?.lastSeen} />],
            ]}
          />
          <div className="cluster">
            <Link href={usageHref(strategy.identifier, hash)}>{t('Review usage')}</Link>
            <Link
              href={'/library?' + new URLSearchParams({ module: strategy.identifier + '@' + hash })}
            >
              {t('Open revision')}
            </Link>
          </div>
        </section>
        <section className="sheet inset stack">
          <h2>{t('Provider scope')}</h2>
          <QueryProblem query={providers} label={t('Providers')} />
          {Object.entries(item.scope).map(([name, scope]) => {
            const p = !stale && providers.data?.rows.find((provider) => provider.name === name);
            return (
              <div className="stack-sm" key={name}>
                <div className="between">
                  <Link href={connectionHref(name)}>{resourceLabel(name)}</Link>
                  {p ? (
                    <ConnectionState state={p.status} pendingStop={p.pendingStop} />
                  ) : (
                    <span className="warning">
                      {providers.isPending ? t('Checking…') : t('Unknown')}
                    </span>
                  )}
                </div>
                <p className="mono">{scope.symbols.join(', ')}</p>
              </div>
            );
          })}
        </section>
      </div>
      <details className="sheet inset">
        <summary>{t('Instance specification')}</summary>
        <CopyButton label={t('Copy specification')} value={formatInstanceSpec(item)} />
        <CodeViewer language="json" label={t('Saved JSON')} value={formatInstanceSpec(item)} />
      </details>
    </div>
  );
}

function Detail({
  id,
  focusJournal,
  query,
  origin,
  choose,
  edit,
}: {
  id: string;
  query: ReturnType<typeof useInstanceQuery>;
  origin?: string;
  choose: (value: Action) => void;
  focusJournal: () => void;
  edit: (item: InstanceSnapshotResponse) => void;
}) {
  const { t } = useLocale();

  const params = useSearchParams();
  const hold = useContextHold();
  const item = query.data;
  const panel = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const view = panel.current;
    return () => {
      if (view?.contains(document.activeElement)) queueMicrotask(focusJournal);
    };
  }, [focusJournal]);
  const tab = params.get('tab') || 'definition';
  const order = params.get('order') ?? undefined;
  const blocked = !!query.error || query.fetchStatus === 'paused';
  const previous = useSnapshotStale(query, runtimeAge, queryKeys.instance(id));
  function switchTab(value: string, orderId?: string) {
    window.history.replaceState(null, '', instanceHref(id, { tab: value, origin, order: orderId }));
  }
  return (
    <div ref={panel} className="page-main">
      <Heading
        title={resourceLabel(id)}
        back={['/instances', t('All instances')]}
        subtitle={
          item && (
            <span className="cluster">
              <InstanceState
                running={previous ? undefined : item.running}
                pendingStop={item.pendingStop}
              />
              <TradingMode dryRun={previous ? undefined : item.strategy.config.dry_run !== false} />
              {item.baseline && !previous ? t('Protected from restore') : item.strategy.identifier}
            </span>
          )
        }
      >
        <Refresh
          queries={[query]}
          label={t('Refresh instance')}
          maxAge={runtimeAge}
          unverified={previous}
        />
        {item && (
          <>
            <RunAction
              id={id}
              originId={item.originId}
              running={item.running}
              pending={item.pendingStop}
              choose={choose}
              stale={previous}
              blocked={blocked}
            />
            <Button
              variant="outline"
              onClick={() => edit(item)}
              disabled={previous || item.pendingStop || !!hold}
            >
              <Pencil aria-hidden />
              {t('Edit settings')}
            </Button>
          </>
        )}
      </Heading>
      <QueryNotice query={query} label={t('Instance')} />
      {item && previous && (
        <Notice title={t('Instance status not verified.')} tone="warning">
          <p>
            {t('Open or unconfirmed at last check: {count}. The saved details may have changed.', {
              count: item.openOrders,
            })}
          </p>
          <div className="cluster">
            {tab !== 'orders' && (
              <Link
                className="inline-flex min-h-12 items-center"
                href={originOrdersHref(item.originId)}
              >
                {t('Orders from this definition')}
              </Link>
            )}
            <Link
              className="inline-flex min-h-12 items-center"
              href={instanceHref(id, { origin, tab: 'orders' })}
            >
              {t('Check orders')}
            </Link>
          </div>
        </Notice>
      )}
      {!previous && !!item?.openOrders && (
        <Notice tone="warning">
          {t(
            '{count} orders are still open or unconfirmed. They stay with their original definition after removal or replacement. No orders will be canceled.',
            { count: item.openOrders },
          )}
          <Link href={instanceHref(id, { origin, tab: 'orders' })}>{t('Check orders')}</Link>
        </Notice>
      )}
      {!previous && item?.pendingStop && (
        <Notice tone="warning">
          {t(
            hold?.uncertainInstances?.includes(id)
              ? 'The restart intent was not verified. Check the stored configuration before restarting the gateway.'
              : 'The runtime has stopped, but cleanup or storage failed. Retry stop before starting again.',
          )}
        </Notice>
      )}
      {item && (
        <>
          <Tabs
            value={['orders', 'executions', 'balances'].includes(tab) ? tab : 'definition'}
            onValueChange={switchTab}
          >
            <TabsList aria-label={t('Instance activity')}>
              <TabsTrigger value="definition">{t('Configuration')}</TabsTrigger>
              <TabsTrigger value="orders">{t('Orders')}</TabsTrigger>
              <TabsTrigger value="executions">{t('Executions')}</TabsTrigger>
              <TabsTrigger value="balances">{t('Balances')}</TabsTrigger>
            </TabsList>
            <TabsContent value="definition">
              <Definition item={item} previous={previous} />
            </TabsContent>
            <TabsContent value="orders" className="sheet inset">
              <Link href={originOrdersHref(item.originId)}>{t('Orders from this definition')}</Link>
              <Orders
                key={item.originId}
                originId={item.originId}
                id={id}
                providers={item.providers}
                inspect={(id) => switchTab('executions', id)}
              />
            </TabsContent>
            <TabsContent value="executions" className="sheet inset">
              <Executions
                key={item.originId}
                originId={item.originId}
                id={id}
                providers={item.providers}
                orderId={order}
                clear={() => switchTab('executions')}
              />
            </TabsContent>
            <TabsContent value="balances" className="sheet inset">
              <AccountBalances providers={item.providers} />
            </TabsContent>
          </Tabs>
          <div className="form-bar">
            <Button
              variant="outline"
              onClick={() => choose({ id, originId: item.originId, task: 'delete' })}
              disabled={previous || item.pendingStop || !!hold}
            >
              <Trash2 aria-hidden />
              {t('Delete instance')}
            </Button>
          </div>
        </>
      )}
    </div>
  );
}

function subscribeDraft(listener: () => void) {
  window.addEventListener('storage', listener);
  return () => window.removeEventListener('storage', listener);
}
export function Instances() {
  const params = useSearchParams();
  const id = params.get('instance'),
    preset = params.get('strategy');
  return (
    <Workspace key={JSON.stringify([id, preset, params.get('create'), params.get('origin')])} />
  );
}

function Workspace() {
  const { t } = useLocale();

  const params = useSearchParams();
  const router = useRouter();
  const id = params.get('instance');
  const requested = !id && params.get('create') === '1';
  const preset = requested ? (params.get('strategy') ?? undefined) : undefined;
  const storage = draftKey(id ?? undefined, preset);
  const restored = useSyncExternalStore<string | null | undefined>(
    subscribeDraft,
    () => draftSnapshot(storage),
    () => undefined,
  );
  const [dismissed, dismiss] = useState(false);
  // Dismissing an old or unreadable target only closes the preview.
  // Reopening must not overwrite it with an editor for a new definition.
  const saved = persistedDraft(restored ?? null);
  const [editing, setEditing] = useState<InstanceSnapshotResponse | 'create'>();
  const [action, choose] = useState<Action>();
  const list = useInstancesQuery(!id);
  const staleList = useSnapshotStale(list, runtimeAge, queryKeys.instances());
  const current = useInstanceQuery(id ?? undefined, !!id);
  const origin = params.get('origin') ?? undefined;
  const detached = origin !== undefined && !!id && current.data?.originId !== origin;
  const journal = useRef<HTMLAnchorElement>(null);
  // Only repair focus if removing the old detail actually displaced it.
  // The replacement link mounts after that detail's layout cleanup.
  const focusJournal = useCallback(() => {
    if (document.activeElement === document.body && !document.querySelector('dialog:modal'))
      journal.current?.focus();
  }, []);
  const reopen = !dismissed && (requested || !!saved);
  // Pin an auto-restored draft just like an explicit edit. Later polls can
  // detach the underlying view but cannot discard text or steal a receipt.
  if (!editing && reopen && id && !detached && current.data) setEditing(current.data);
  const close = () => {
    dismiss(true);
    setEditing(undefined);
    if (requested) router.replace('/instances');
  };
  const visible = restored !== undefined && (editing || (reopen && !detached));
  return (
    <>
      {id && detached ? (
        <div className="page-main">
          <Heading title={resourceLabel(id)} back={['/instances', t('All instances')]}>
            <Refresh queries={[current]} label={t('Refresh instance')} maxAge={runtimeAge} />
          </Heading>
          <QueryNotice query={current} label={t('Instance')} />
          {current.data && (
            <Notice tone="warning" announce>
              {t('This name now belongs to a different instance.')}
            </Notice>
          )}
          <Link
            ref={journal}
            className="inline-flex min-h-12 items-center"
            href={originOrdersHref(origin)}
          >
            {t('Orders from this definition')}
          </Link>
        </div>
      ) : id ? (
        <Detail
          key={id}
          id={id}
          origin={origin}
          query={current}
          focusJournal={focusJournal}
          choose={choose}
          edit={setEditing}
        />
      ) : (
        <div className="page-main">
          <Heading title={t('Strategy instances')}>
            <Refresh
              queries={[list]}
              label={t('Refresh instances')}
              maxAge={runtimeAge}
              unverified={staleList}
            />
            <Button onClick={() => setEditing('create')}>
              <Plus aria-hidden />
              {t('Create instance')}
            </Button>
          </Heading>
          <QueryNotice query={list} label={t('Instances')} />
          {list.data && (
            <List
              items={list.data}
              choose={choose}
              stale={staleList}
              blocked={!!list.error || list.fetchStatus === 'paused'}
            />
          )}
        </div>
      )}
      {action && !detached && (
        <RuntimeAction
          action={action}
          close={() => choose(undefined)}
          removed={() => {
            choose(undefined);
            router.replace('/instances');
          }}
        />
      )}
      {visible &&
        (id && !editing ? (
          <div className="stack">
            <QueryNotice query={current} label={t('Instance to edit')} />
            {saved && (!!current.error || current.fetchStatus === 'paused') && (
              <details className="sheet inset">
                <summary>{t('Saved draft')}</summary>
                <SavedInstanceDraft saved={saved} />
              </details>
            )}
            <Button variant="outline" onClick={close}>
              {t('Close editor')}
            </Button>
          </div>
        ) : (
          <InstanceEditor
            base={editing === 'create' ? undefined : editing}
            saved={saved}
            preset={preset}
            close={close}
            done={(id) => {
              dismiss(true);
              setEditing(undefined);
              // The mutation already refreshed this detail. Navigating to
              // the same URL again can cancel the operator's next navigation.
              const target = instanceHref(id);
              if (window.location.pathname + window.location.search !== target)
                router.replace(target);
            }}
          />
        ))}
    </>
  );
}
