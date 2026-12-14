'use client';
import { useContextHold } from '@/components/context-status';
import { useControlReview } from '@/lib/hooks/use-control-review';
import { ProviderFailure } from './provider-failure';
import { useLocale } from '@/components/providers/locale-provider';

import { useState } from 'react';
import { useRouter, useSearchParams } from 'next/navigation';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { Pencil, Play, Plus, Square, Trash2 } from 'lucide-react';
import type { Provider, ProviderDetail, ProviderStatus } from '@/lib/types';
import {
  useDeleteProviderMutation,
  useProviderView,
  useProviderInventoryStale,
  useProvidersQuery,
  useStartProviderMutation,
  useStopProviderMutation,
} from '@/lib/hooks/use-providers';
import { connectionHref, instanceHref, literal, resourceLabel } from '@/lib/display';
import { Button } from '@/components/ui/button';
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs';
import { Heading, QueryNotice, Refresh, Empty, Notice } from '@/components/feedback';
import { Filters, SelectField } from '@/components/fields';
import { ProviderAccess, ConnectionState, Status } from '@/components/states';
import { ProviderDependencies } from './provider-dependencies';
import { Facts, Records } from '@/components/records';
import { ProviderImpact, useProviderImpact } from '@/components/provider-impact';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { ProviderBalances } from '@/components/history';
import { unchanged, verifyProvider, reviewProvider } from './provider-review';
import { ProviderForm } from './provider-form';
import { ConnectionsNav } from './subnav';
import { InstrumentBrowser } from './instrument-browser';

type ProviderTask = 'start' | 'stop' | 'delete' | 'edit';
type Target = { task: ProviderTask; provider: Provider };
const statusOptions: Record<ProviderStatus, import('@/lib/locale').Message> = {
  pending: 'Not started',
  starting: 'Starting',
  running: 'Running',
  stopped: 'Stopped',
  failed: 'Failed',
};

function ChangeState({
  provider,
  disabled,
  act,
}: {
  provider: Provider | ProviderDetail;
  disabled?: boolean;
  act: (task: ProviderTask) => void;
}) {
  const { t } = useLocale();

  const hold = useContextHold();
  const running = provider.running || provider.pendingStop;
  const locked =
    !!hold &&
    (!running || (!!hold.uncertainProviders?.includes(provider.name) && !provider.running));
  return (
    <Button
      variant="outline"
      aria-haspopup="dialog"
      size="sm"
      disabled={disabled || locked || provider.status === 'starting'}
      aria-label={t(
        provider.pendingStop
          ? locked
            ? 'Verify storage for {name}'
            : 'Retry stopping {name}'
          : running
            ? 'Stop provider {name}'
            : 'Start provider {name}',
        {
          name: resourceLabel(provider.name),
        },
      )}
      onClick={() => act(running ? 'stop' : 'start')}
    >
      {running ? <Square aria-hidden /> : <Play aria-hidden />}
      {provider.pendingStop
        ? t(locked ? 'Check storage' : 'Retry stop')
        : running
          ? t('Stop')
          : provider.status === 'starting'
            ? t('Starting…')
            : t('Start')}
    </Button>
  );
}

function ProviderTaskDialog({
  target,
  close,
  done,
}: {
  target: Target;
  close: () => void;
  done: (action: ProviderTask) => void;
}) {
  const { t } = useLocale();

  const start = useStartProviderMutation();
  const stop = useStopProviderMutation();
  const remove = useDeleteProviderMutation();
  const { provider, task } = target;
  const { name, dependentInstances: dependencies = [] } = provider;
  const query = useProvidersQuery();
  const current = query.data?.rows.find((p) => p.name === name);
  const review = useControlReview(() => reviewProvider(provider), task !== 'edit');
  const impact = useProviderImpact(task === 'delete' && review.data ? [name] : []);
  if (task === 'edit')
    return <ProviderForm close={close} provider={provider} done={() => done('edit')} />;
  const changed = !unchanged(provider, current);
  const blocked = !review.data
    ? t(
        review.error
          ? 'Cannot confirm instance dependencies. Refresh and retry.'
          : 'Reading instances…',
      )
    : changed || query.error || query.fetchStatus === 'paused'
      ? t('Provider state changed or is unavailable. Reopen this action after refreshing.')
      : task === 'delete' && dependencies.length
        ? t('Remove the dependent instances before deleting this provider.')
        : undefined;
  const action = {
    start: t('Start provider'),
    stop: t(provider.pendingStop ? 'Retry stop' : 'Stop provider'),
    delete: t('Delete provider'),
  }[task];
  return (
    <ConfirmDialog
      size={task === 'delete' ? 'default' : 'compact'}
      configWrite={task !== 'stop'}
      expireOnFailure
      renderFailure={(error) => <ProviderFailure error={error} />}
      action={action}
      title={action}
      summary={
        <strong>
          {resourceLabel(name)} · {provider.identifier}
        </strong>
      }
      onClose={close}
      blocked={impact.blocked ?? blocked}
      destructive={task !== 'start'}
      onConfirm={async (beforeSend) => {
        const transferReview = task === 'delete' ? await impact.verify() : undefined;
        beforeSend();
        await verifyProvider(provider);
        beforeSend();
        if (task === 'delete')
          return remove.mutateAsync({ ...review.data!, transferReview, beforeSend });
        return (task === 'start' ? start : stop).mutateAsync({ ...review.data!, beforeSend });
      }}
      onSuccess={() => done(task)}
    >
      <p>
        {task === 'start'
          ? t(
              'The gateway will connect to this venue, using any stored credentials. Instances do not start automatically.',
            )
          : task === 'stop'
            ? t(
                'This stops all running instances below and disconnects the provider. Open orders remain at the venue.',
              )
            : t('This disconnects the provider and removes its settings and stored credentials.')}
      </p>
      {task === 'delete' && <ProviderImpact removing check={impact} />}
      <QueryNotice query={review} label={t('Instance dependencies')} />
      {review.data && <ProviderDependencies items={review.data.input.dependents} />}
    </ConfirmDialog>
  );
}

function ProviderList({
  items,
  disabled,
  choose,
}: {
  items: Provider[];
  disabled: boolean;
  choose: (target: Target) => void;
}) {
  const { t, amount, label } = useLocale();

  const [search, change] = useState('');
  const [state, filter] = useState('');
  const q = search.trim().toLowerCase();
  const visible = items.filter(
    (p) =>
      (!state || state === p.status) &&
      [p.name, p.identifier, ...(p.dependentInstances ?? [])].some((value) =>
        value.toLowerCase().includes(q),
      ),
  );
  if (!items.length && disabled)
    return <p className="hint">{t('Connection status not verified.')}</p>;
  if (!items.length)
    return (
      <section className="sheet">
        <Empty title={t('No providers configured')}>
          <p>
            {t(
              'Each provider connects one gateway name to a venue. Check the adapter settings first, or create a connection with public market data.',
            )}
          </p>
          <Link href="/connections/adapters">{t('Compare adapters')}</Link>
        </Empty>
      </section>
    );
  return (
    <section className="sheet">
      <div className="inset stack">
        <Filters label={t('Provider, adapter or instance')} search={search} change={change}>
          <SelectField
            label={t('Connection state')}
            value={state}
            onChange={(event) => filter(event.target.value)}
          >
            <option value="">{t('All states')}</option>
            {Object.entries(statusOptions).map(([id, label]) => (
              <option value={id} key={id}>
                {t(label)}
              </option>
            ))}
          </SelectField>
          <Button
            variant="outline"
            onClick={() => {
              change('');
              filter('');
            }}
          >
            {t('Reset filters')}
          </Button>
        </Filters>
        <p className="hint" role="status">
          {disabled
            ? t('Filters and sorting use the last response. Refresh to check current status.')
            : t('{visible} of {total} providers', { visible: visible.length, total: items.length })}
        </p>
      </div>
      <Records
        key={JSON.stringify([q, state])}
        label={t('Providers')}
        items={visible}
        pageSize={25}
        identify={(item) => item.name}
        empty={
          <Empty title={t(disabled ? 'Connection status not verified.' : 'No matching providers')}>
            {!disabled && <p>{t('Clear the filters or try an instance ID.')}</p>}
          </Empty>
        }
        columns={[
          {
            title: t('Provider'),
            width: '26%',
            sort: (item) => item.name,
            cell: (item) => (
              <>
                <Link href={connectionHref(item.name)}>{resourceLabel(item.name)}</Link>
                <span className="hint block">
                  {item.identifier}
                  {item.baseline ? ' · ' + t('Gateway configuration') : ''}
                  <span className="block">
                    {disabled ? (
                      t('Connection status not verified.')
                    ) : (
                      <ProviderAccess provider={item} />
                    )}
                  </span>
                </span>
              </>
            ),
          },
          {
            title: t('State'),
            sort: (item) => item.status,
            cell: (item) => (
              <div className="stack-sm items-start">
                {disabled ? (
                  <Status tone="warn">{t('Unknown')}</Status>
                ) : (
                  <ConnectionState state={item.status} pendingStop={item.pendingStop} />
                )}
                {!disabled && item.startupError && (
                  <p className="danger text-sm">{label(item.startupError)}</p>
                )}
              </div>
            ),
          },
          {
            title: t('Instruments'),
            sort: (item) => item.instrumentCount,
            numeric: true,
            cell: (item) =>
              disabled ? t('Unknown') : item.running ? amount(item.instrumentCount) : t('Offline'),
          },
          {
            title: t('Instances'),
            numeric: true,
            sort: (item) => item.dependentInstanceCount ?? 0,
            cell: (item) => (disabled ? t('Unknown') : amount(item.dependentInstanceCount ?? 0)),
          },
          {
            title: t('Actions'),
            width: '24%',
            cell: (item) => (
              <div className="cluster">
                <ChangeState
                  provider={item}
                  act={(task) => choose({ task, provider: item })}
                  disabled={disabled}
                />
                <Link
                  className="inline-flex min-h-12 items-center text-sm"
                  href={connectionHref(item.name, 'balances')}
                >
                  {t('Balances')}
                </Link>
              </div>
            ),
          },
        ]}
      />
    </section>
  );
}

function Detail({
  name,
  tab,
  choose,
  inventory,
}: {
  inventory: ReturnType<typeof useProvidersQuery>;
  name: string;
  tab: string;
  choose: (target: Target) => void;
}) {
  const { t, label } = useLocale();

  const hold = useContextHold();
  const { query, item, verified } = useProviderView(name, inventory);
  const disabled = !verified || item?.status === 'starting';
  function act(task: ProviderTask) {
    if (item) choose({ task, provider: { ...item, adapter: item.identifier } });
  }
  return (
    <div className="page-main">
      <Heading
        title={resourceLabel(name)}
        back={['/connections', t('All providers')]}
        subtitle={
          item && (
            <span className="cluster">
              {verified ? (
                <ConnectionState state={item.status} pendingStop={item.pendingStop} />
              ) : (
                <Status tone="warn">{t('Unknown')}</Status>
              )}
              {label(item.adapter.displayName ?? item.identifier)} ·{' '}
              {item.baseline ? t('Gateway configuration') : t('Dynamic provider')}
            </span>
          )
        }
      >
        <Refresh
          queries={verified ? [inventory] : [inventory, query]}
          maxAge={30_000}
          unverified={!verified}
          label={t('Refresh provider')}
        />
        {item && <ChangeState provider={item} act={act} disabled={disabled} />}
        {item && !item.baseline && (
          <Button
            variant="outline"
            disabled={disabled || !!hold || item.pendingStop}
            onClick={() => act('edit')}
          >
            <Pencil aria-hidden />
            {t('Edit settings')}
          </Button>
        )}
      </Heading>
      <QueryNotice query={inventory} label={t('Providers')} />
      {!inventory.isPending && <QueryNotice query={query} label={t('Provider')} />}
      {item && !verified && (
        <Notice tone="warning" announce>
          {t('Connection status not verified.')}
        </Notice>
      )}
      {item && (
        <>
          {verified && item.pendingStop && (
            <Notice tone="warning">
              {t(
                hold?.uncertainProviders?.includes(name)
                  ? 'The restart intent was not verified. Check the stored configuration before restarting the gateway.'
                  : 'The runtime has stopped, but cleanup or storage failed. Retry stop before starting again.',
              )}
            </Notice>
          )}
          {verified && item.running && !item.credentialsConfigured && (
            <p className="hint">
              <ProviderAccess provider={item} />
            </p>
          )}
          {verified && item.credentialsConfigured && item.running && (
            <Notice announce tone={item.executionReady ? 'success' : 'warning'}>
              {t('Order stream: {status}', {
                status: t(item.executionReady ? 'Private stream subscribed' : 'Not ready'),
              })}
            </Notice>
          )}
          {verified && item.status === 'starting' && (
            <Notice announce>
              {t('Startup requested. Checking the connection every two seconds.')}
            </Notice>
          )}
          {verified && item.startupError && (
            <Notice title={t('Startup failed')} tone="danger">
              {label(item.startupError)}
            </Notice>
          )}
          {item.baseline && (
            <Notice>
              {t(
                'Edit this provider in the gateway configuration. Context replacement leaves it unchanged.',
              )}
            </Notice>
          )}
          <Tabs
            value={tab}
            onValueChange={(value) =>
              window.history.replaceState(null, '', connectionHref(name, value))
            }
          >
            <TabsList aria-label={t('Provider details')}>
              <TabsTrigger value="instruments">{t('Instruments')}</TabsTrigger>
              <TabsTrigger value="balances">{t('Balances')}</TabsTrigger>
              <TabsTrigger value="settings">{t('Settings')}</TabsTrigger>
            </TabsList>
            <TabsContent value="instruments" className="sheet inset">
              <InstrumentBrowser
                key={item.revision}
                items={item.instruments}
                status={verified ? item.status : undefined}
              />
            </TabsContent>
            <TabsContent value="balances" className="sheet inset">
              <div className="between pb-4">
                <p className="hint measure">
                  {verified &&
                    t(
                      item.credentialsConfigured
                        ? 'Credentials are configured. Account permissions have not been verified.'
                        : 'No private credentials are configured. Balances may show older snapshots.',
                    )}
                </p>
                <Link href={'/transfers?' + new URLSearchParams({ provider: name })}>
                  {t('Check account and transfers')}
                </Link>
              </div>
              <ProviderBalances name={name} />
            </TabsContent>
            <TabsContent value="settings" className="sheet inset stack">
              <h2>{t('Stored settings')}</h2>
              <p className="hint">
                {t('The gateway removes sensitive fields before returning settings.')}
              </p>
              <Facts
                rows={Object.entries(item.settings).map(([key, value]) => [
                  key,
                  <code key={key}>{literal(value)}</code>,
                ])}
              />
              {!Object.keys(item.settings).length && <p>{t('No public overrides reported.')}</p>}
              <Link href="/connections/adapters">{t('Check adapter defaults')}</Link>
            </TabsContent>
          </Tabs>
          <section className="sheet inset stack">
            <h2>{t('Dependent instances')}</h2>
            {item.dependentInstances?.length ? (
              <div className="cluster">
                {item.dependentInstances.map((id) => (
                  <Link
                    className="inline-flex min-h-12 items-center"
                    key={id}
                    href={instanceHref(id)}
                  >
                    {resourceLabel(id)}
                  </Link>
                ))}
              </div>
            ) : (
              <p className="muted">{t('No instances use this provider.')}</p>
            )}
            {!item.baseline && (
              <div className="form-bar">
                {!!item.dependentInstanceCount && (
                  <span className="hint">{t('Remove dependencies before deleting.')}</span>
                )}
                <Button
                  variant="outline"
                  disabled={disabled || !!hold || item.pendingStop || !!item.dependentInstanceCount}
                  onClick={() => act('delete')}
                >
                  <Trash2 aria-hidden />
                  {t('Delete provider')}
                </Button>
              </div>
            )}
          </section>
        </>
      )}
    </div>
  );
}

export function Connections() {
  const params = useSearchParams();
  // Returning through history may keep this route mounted, but never
  // carry an editor or confirmation into a different connection.
  return <Workspace key={JSON.stringify([params.get('provider'), params.get('adapter')])} />;
}

function Workspace() {
  const { t } = useLocale();

  const params = useSearchParams();
  const router = useRouter();
  const [target, choose] = useState<Target>();
  const [adding, add] = useState(false);
  const detail = params.get('provider');
  const preset = params.get('adapter');
  const tab = params.get('tab');
  const query = useProvidersQuery();
  const stale = useProviderInventoryStale(query);
  const close = () => {
    choose(undefined);
    add(false);
    if (preset) router.replace('/connections');
  };
  return (
    <>
      {detail ? (
        <Detail
          key={detail}
          inventory={query}
          name={detail}
          tab={tab === 'settings' || tab === 'balances' ? tab : 'instruments'}
          choose={choose}
        />
      ) : (
        <div className="page-main">
          <Heading title={t('Connections')}>
            <Refresh
              queries={[query]}
              label={t('Refresh providers')}
              maxAge={30_000}
              unverified={stale}
            />
            <Button onClick={() => add(true)}>
              <Plus aria-hidden />
              {t('Add provider')}
            </Button>
          </Heading>
          <ConnectionsNav />
          <QueryNotice query={query} label={t('Providers')} />
          {query.data && <ProviderList items={query.data.rows} choose={choose} disabled={stale} />}
        </div>
      )}
      {(adding || preset) && !detail && (
        <ProviderForm
          preset={preset ?? undefined}
          close={close}
          done={(name) => {
            add(false);
            router.replace(connectionHref(name));
          }}
        />
      )}
      {target && (
        <ProviderTaskDialog
          target={target}
          close={close}
          done={(action) => {
            close();
            if (action === 'delete') router.replace('/connections');
          }}
        />
      )}
    </>
  );
}
