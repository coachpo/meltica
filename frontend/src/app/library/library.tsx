'use client';
import { SourceOrigin } from '@/components/source-origin';
import { useAccess } from '@/components/access';
import { moduleKey } from '@/lib/strategy-selector';

import { useLocale } from '@/components/providers/locale-provider';

import { useEffect, useRef, useState } from 'react';
import { useRouter, useSearchParams } from 'next/navigation';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { Download, FileCode, GitBranch, Plus, RotateCw, Trash2 } from 'lucide-react';
import {
  useExportStrategyRegistryQuery,
  useStrategyModuleQuery,
  useStrategyModulesQuery,
} from '@/lib/hooks/use-strategies';
import { exportStrategyRegistry } from '@/lib/api/strategies';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import { downloadJSON, shortHash, usageHref, resourceLabel } from '@/lib/display';
import type { StrategyModuleResolution, StrategyModuleSummary } from '@/lib/types';
import { Button } from '@/components/ui/button';
import { useToast } from '@/components/ui/toast-provider';
import {
  Heading,
  QueryProblem,
  QueryNotice,
  Refresh,
  Empty,
  Notice,
  Digest,
  Failure,
} from '@/components/feedback';
import { Field } from '@/components/fields';
import { Records } from '@/components/records';
import { Pagination } from '@/components/pagination';
import { SchemaTable } from '@/components/settings-fields';
import { type Editing, ModuleEditor, type Source, SourceView } from './editor';
import { Usage } from './usage';
import { RevisionAction, type RevisionTask } from './tag-actions';
import { CatalogDelta } from './catalog-delta';
import { RefreshRuntime } from './refresh';
import { canonicalHash } from '@/lib/strategy-selector';
import { previewStaged, matchesRegistry } from './revisions';

type Panel =
  | { type: 'source'; value: Source }
  | { type: 'editor'; editing?: Editing }
  | { type: 'refresh'; preset?: string }
  | { type: 'usage'; value: string };
type Show = (next: Panel) => void;

function href(name: string, hash?: string) {
  return '/library?' + new URLSearchParams({ module: hash ? name + '@' + hash : name });
}

function catalogId(target: 'review' | 'module', name: string) {
  return 'library-' + target + '-' + encodeURIComponent(name);
}

function Catalog({ show, staged }: { show: Show; staged?: StrategyModuleResolution }) {
  const { t, amount } = useLocale();

  const [name, setName] = useState('');
  const [digest, setDigest] = useState('');
  const [filters, setFilters] = useState({ strategy: '', hash: '', offset: 0, limit: 25 });
  const [failed, setFailure] = useState<unknown>();
  const [downloading, download] = useState(false);
  const screen = useReviewScope();
  const registry = useExportStrategyRegistryQuery(true);
  const loaded = useStrategyModulesQuery();
  const filtered = !!filters.strategy || !!filters.hash;
  const { show: notify } = useToast();
  const catalog = loaded.data?.modules ?? [];
  const pending = registry.data && loaded.data ? previewStaged(registry.data, catalog) : [];
  const matches = catalog.filter(
    (module) =>
      (!filters.strategy || module.name === filters.strategy) &&
      (!filters.hash || module.revisions.some((r) => r.hash === filters.hash)),
  );
  const { limit } = filters;
  const offset = Math.min(
    filters.offset,
    Math.max(0, Math.ceil(matches.length / limit) - 1) * limit,
  );
  const page = matches.slice(offset, offset + limit);
  const selected = (item: StrategyModuleSummary) => filters.hash || item.selectedRevisionHash;
  async function exportRegistry() {
    if (downloading) return;
    const { active } = screen.capture();
    download(true);
    setFailure(undefined);
    try {
      const manifest = await exportStrategyRegistry();
      if (!active()) return;
      downloadJSON(manifest, 'meltica-registry');
      notify({ variant: 'success', title: 'Registry download requested' });
    } catch (e) {
      if (active()) setFailure(e);
    } finally {
      download(false);
    }
  }
  const loading = [registry, loaded].some(
    (query) => query.isPending && query.fetchStatus !== 'paused',
  );
  const filterable = Boolean(catalog.length || filtered || name || digest);
  const firstRegistration =
    !filterable && !staged && loaded.isSuccess && registry.isSuccess && pending.length === 0;
  const refreshAction = (
    <Button id="refresh-catalog" variant="outline" onClick={() => show({ type: 'refresh' })}>
      <RotateCw aria-hidden />
      {t('Refresh runtime')}
    </Button>
  );
  const gitAction = (
    <Button variant="outline" asChild>
      <Link href="/library/sources">
        <GitBranch aria-hidden />
        {t('Git sources')}
      </Link>
    </Button>
  );
  const localAction = (
    <Button onClick={() => show({ type: 'editor' })}>
      <Plus aria-hidden />
      {t('Register module')}
    </Button>
  );
  return (
    <div className="page-main">
      <Heading title={t('Strategy library')}>
        <Refresh queries={[registry, loaded]} label={t('Reload library')} />

        {!firstRegistration && !loading && (
          <>
            {refreshAction}
            {gitAction}
            {localAction}
          </>
        )}
      </Heading>
      <QueryProblem query={registry} label={t('Registry')} />
      {pending.length > 0 && (
        <Notice title={t('Registry changes waiting for refresh')} tone="warning">
          {pending.map((row) => (
            <div
              key={row.name}
              className="between"
              role="group"
              aria-label={t('Staged changes · {name}', { name: resourceLabel(row.name) })}
            >
              <CatalogDelta change={row} />
              <Button
                size="sm"
                variant="outline"
                id={catalogId('review', row.name)}
                onClick={() => show({ type: 'refresh', preset: row.name })}
              >
                {t('Review refresh')}
              </Button>
            </div>
          ))}
        </Notice>
      )}
      {staged && !pending.some((item) => item.name === staged.name) && (
        <Notice title={t('Revision staged')} tone="success">
          <div className="between">
            <span>
              {resourceLabel(staged.name)} · {resourceLabel(staged.tag)} · {shortHash(staged.hash)}
            </span>
            <Button
              variant="outline"
              id={catalogId('review', staged.name)}
              onClick={() => show({ type: 'refresh', preset: staged.name })}
            >
              {t('Review refresh')}
            </Button>
          </div>
        </Notice>
      )}
      {firstRegistration ? (
        <section className="sheet divide">
          <div className="inset stack-sm">
            <h2>{t('Register your first strategy')}</h2>
            <p className="hint">
              {t('Refresh the runtime after registration. No instance starts automatically.')}
            </p>
          </div>
          <div className="inset between">
            <div className="stack-sm measure">
              <h3>{t('From a repository')}</h3>
              <p className="hint">
                {t('Sync a source, inspect the scripts and select the revisions to register.')}
              </p>
            </div>
            {gitAction}
          </div>
          <div className="inset between">
            <div className="stack-sm measure">
              <h3>{t('From local JavaScript')}</h3>
              <p className="hint">
                {t('Open a file, paste code or start from the module template.')}
              </p>
            </div>
            {localAction}
          </div>
        </section>
      ) : (
        <section className="sheet">
          {filterable && (
            <div className="inset stack">
              <div className="between">
                <h2>{t('Loaded modules')}</h2>
                {loaded.data && (
                  <span role="status" className="hint">
                    {t('{count} of {total} modules', {
                      count: matches.length,
                      total: loaded.data.total,
                    })}
                  </span>
                )}
              </div>
              <form
                className="filter-row"
                onSubmit={(event) => {
                  event.preventDefault();
                  setFilters({
                    strategy: moduleKey(name.trim()),
                    hash: canonicalHash(digest.trim()) ?? digest.trim(),
                    offset: 0,
                    limit,
                  });
                }}
              >
                <Field
                  label={t('Exact strategy name')}
                  type="search"
                  value={name}
                  onChange={(event) => setName(event.target.value)}
                />
                <Field
                  label={t('Revision hash')}
                  type="search"
                  value={digest}
                  spellCheck={false}
                  onChange={(event) => setDigest(event.target.value)}
                />
                <Button type="submit" variant="outline">
                  {t('Apply filters')}
                </Button>
                <Button
                  variant="link"
                  onClick={() => {
                    setName('');
                    setDigest('');
                    setFilters({ strategy: '', hash: '', limit, offset: 0 });
                  }}
                >
                  {t('Reset filters')}
                </Button>
              </form>
              {filtered && (
                <p className="hint">
                  {t('Applied:')} {filters.strategy} {filters.hash}
                </p>
              )}
            </div>
          )}
          <QueryNotice query={loaded} label={t('Modules')} />
          {loaded.data && (
            <Pagination
              label={t('Strategy modules')}
              result={{ total: matches.length }}
              offset={offset}
              limit={limit}
              onChange={(offset, limit) => setFilters({ ...filters, offset, limit })}
            >
              <Records
                label={t('Strategy modules')}
                items={page}
                identify={(item) => item.name}
                empty={
                  <Empty title={filtered ? t('No matching modules') : t('No loaded modules')}>
                    {filtered ? (
                      <p>{t('Check the full name and digest, or reset the filters.')}</p>
                    ) : (
                      (pending.length > 0 || staged) && (
                        <p>
                          {t(
                            'Review and confirm a runtime refresh to make the registered revisions available.',
                          )}
                        </p>
                      )
                    )}
                  </Empty>
                }
                columns={[
                  {
                    title: t('Strategy'),
                    width: '26%',
                    cell: (item) => (
                      <>
                        <Link
                          id={catalogId('module', item.name)}
                          href={href(item.name, filters.hash)}
                        >
                          {item.metadata.displayName}
                        </Link>
                        <span className="mono muted block">{resourceLabel(item.name)}</span>
                      </>
                    ),
                  },
                  {
                    title: filters.hash ? t('Matched revision') : t('Loaded latest'),
                    width: '28%',
                    cell: (item) => {
                      const hash = selected(item);
                      const rev = item.revisions.find((r) => r.hash === hash);
                      return (
                        <>
                          <span className="hint">
                            {rev?.tag ? resourceLabel(rev.tag) + ' · ' : ''}
                            {amount(rev?.size)} B
                          </span>
                          <Digest value={hash} />
                          {rev?.origin.kind === 'git' && (
                            <SourceOrigin compact origin={rev.origin} contract={rev.contract} />
                          )}
                        </>
                      );
                    },
                  },
                  {
                    title: t('Versions'),
                    width: '15%',
                    cell: (item) => (
                      <Link className="inline-flex items-center min-h-12" href={href(item.name)}>
                        {t('{count} revisions', { count: item.revisions.length })}
                      </Link>
                    ),
                  },
                  {
                    title: t('Inspect revision'),
                    cell: (item) => (
                      <div className="cluster">
                        <Button
                          variant="outline"
                          size="sm"
                          aria-label={
                            t('View source') + ' · ' + item.name + ' · ' + shortHash(selected(item))
                          }
                          onClick={() =>
                            show({
                              type: 'source',
                              value: {
                                file: item.file,
                                restricted: item.sourceRestricted,
                                name: item.name,
                                hash: selected(item),
                              },
                            })
                          }
                        >
                          {t('View source')}
                        </Button>
                        <Button
                          variant="link"
                          size="sm"
                          aria-label={
                            t('View usage') + ' · ' + item.name + ' · ' + shortHash(selected(item))
                          }
                          onClick={() =>
                            show({ type: 'usage', value: item.name + '@' + selected(item) })
                          }
                        >
                          {t('View usage')}
                        </Button>
                      </div>
                    ),
                  },
                ]}
              />
            </Pagination>
          )}
        </section>
      )}
      {(!loaded.isPending || loaded.fetchStatus === 'paused') && (
        <div className="cluster">
          {firstRegistration && refreshAction}
          <Button
            variant="outline"
            aria-disabled={downloading || undefined}
            aria-busy={downloading}
            onClick={exportRegistry}
          >
            <Download aria-hidden />
            {downloading ? t('Reading registry…') : t('Download registry')}
          </Button>
        </div>
      )}
      <Failure title={t('Registry download failed')} error={failed} />
    </div>
  );
}

function ModuleDetail({ identifier, show }: { identifier: string; show: Show }) {
  const { t, amount, label } = useLocale();

  const router = useRouter();
  const access = useAccess();
  const query = useStrategyModuleQuery(identifier, true, access.hasToken);
  const [task, act] = useState<RevisionTask>();
  const registry = useExportStrategyRegistryQuery(true);
  const item = query.data;
  const hash = item?.selectedRevisionHash ?? '';
  const selector = item?.name + '@' + hash;
  const active = item?.tagAliases.latest === hash;
  const staged = !!item && !!registry.data && !matchesRegistry(registry.data, item);
  const locked =
    staged ||
    !registry.data ||
    !!registry.error ||
    !!query.error ||
    [registry, query].some((q) => q.fetchStatus === 'paused');
  return (
    <div className="page-main">
      <Heading
        title={item?.metadata.displayName ?? identifier}
        back={['/library', t('All modules')]}
        subtitle={item && resourceLabel(item.name)}
      >
        <Refresh queries={[query, registry]} label={t('Reload revision')} />
        {item && (
          <>
            <Button variant="outline" onClick={() => show({ type: 'refresh', preset: item.name })}>
              {t('Refresh runtime')}
            </Button>
            <Button asChild>
              <Link href={'/instances?' + new URLSearchParams({ create: '1', strategy: selector })}>
                {t('Use this revision')}
              </Link>
            </Button>
          </>
        )}
      </Heading>
      <QueryNotice query={query} label={t('Revision')} />
      <QueryProblem query={registry} label={t('Registry')} />
      {staged && (
        <Notice tone="warning" title={t('Registry changes waiting for refresh')}>
          {t(
            'Refresh the runtime before changing this module. The registry and the loaded revisions differ.',
          )}
        </Notice>
      )}
      {item && (
        <>
          <section className="sheet inset stack">
            <div className="between">
              <h2>
                {resourceLabel(item.selectedRevisionTag)}
                {active ? ' · ' + t('Latest') : ''}
              </h2>
              <div className="cluster">
                <Button
                  variant="outline"
                  onClick={() =>
                    show({
                      type: 'source',
                      value: {
                        name: item.name,
                        hash,
                        file: item.file,
                        restricted: item.sourceRestricted,
                      },
                    })
                  }
                >
                  <FileCode aria-hidden />
                  {t('View source')}
                </Button>
                <Button variant="outline" asChild>
                  <Link
                    href={'/lab?' + new URLSearchParams({ mode: 'backtest', strategy: selector })}
                  >
                    {t('Backtest revision')}
                  </Link>
                </Button>
                <Button variant="outline" onClick={() => show({ type: 'usage', value: selector })}>
                  {t('View usage')}
                </Button>
              </div>
            </div>
            {item.metadata.description && <p>{label(item.metadata.description)}</p>}
            <Digest value={hash} full />
            <SourceOrigin origin={item.origin} contract={item.contract} />
            <p className="hint">
              {item.file} · {amount(item.size)} B · {item.path}
            </p>
            <div className="cluster">
              {t('Events')}{' '}
              {item.metadata.events.map((event) => (
                <span className="tag" key={event}>
                  {event}
                </span>
              ))}
            </div>
            <details>
              <summary>
                {t('Configuration fields ({count})', { count: item.metadata.config.length })}
              </summary>
              <SchemaTable schema={item.metadata.config} />
            </details>
          </section>
          <section className="sheet">
            <div className="section-head inset">
              <h2>{t('Revisions')}</h2>
              <Button
                variant="outline"
                disabled={locked}
                onClick={() => act({ type: 'assign', hash })}
              >
                {t('Assign tag')}
              </Button>
            </div>
            <Records
              label={t('Revision history')}
              items={item.revisions}
              identify={(rev) => rev.hash}
              pageSize={10}
              columns={[
                {
                  title: t('Version'),
                  cell: (rev) => (
                    <div className="stack-sm">
                      <Link href={href(item.name, rev.hash)}>
                        {rev.tag ? resourceLabel(rev.tag) : shortHash(rev.hash)}
                      </Link>
                      <span className="hint">
                        {amount(rev.size)} B {rev.retired ? '· ' + t('Retired') : ''}
                      </span>
                      <SourceOrigin compact origin={rev.origin} contract={rev.contract} />
                      <details>
                        <summary>{t('File path')}</summary>
                        <code>{rev.path}</code>
                      </details>
                    </div>
                  ),
                },
                { title: t('Digest'), cell: (rev) => <Digest value={rev.hash} /> },
                {
                  title: t('Aliases'),
                  cell: (rev) => (
                    <span>
                      {Object.keys(item.tagAliases)
                        .filter((tag) => item.tagAliases[tag] === rev.hash)
                        .join(', ') || t('None')}
                    </span>
                  ),
                },
                {
                  title: t('Actions'),
                  width: '36%',
                  cell: (rev) => (
                    <div className="cluster">
                      <Link
                        className="inline-flex items-center min-h-12"
                        href={usageHref(item.name, rev.hash)}
                      >
                        {t('Usage')}
                      </Link>
                      {item.tagAliases.latest !== rev.hash && (
                        <Button
                          variant="outline"
                          size="sm"
                          disabled={locked}
                          onClick={() => act({ type: 'assign', tag: 'latest', hash: rev.hash })}
                        >
                          {t('Promote to latest')}
                        </Button>
                      )}
                      <Button
                        variant="ghost"
                        size="icon"
                        aria-label={t('Delete revision {hash}', { hash: shortHash(rev.hash) })}
                        disabled={locked}
                        onClick={() => act({ type: 'remove', hash: rev.hash })}
                      >
                        <Trash2 aria-hidden />
                      </Button>
                    </div>
                  ),
                },
              ]}
            />
          </section>
          <section className="sheet">
            <div className="inset">
              <h2>{t('Tags')}</h2>
            </div>
            <Records
              label={t('Revision aliases')}
              items={Object.entries(item.tagAliases)}
              identify={(entry) => entry[0]}
              dense
              pageSize={10}
              columns={[
                {
                  title: t('Tag'),
                  sort: (entry) => entry[0],
                  cell: ([tag]) => <code>{resourceLabel(tag)}</code>,
                },
                { title: t('Target'), cell: ([, hash]) => <Digest value={hash} /> },
                {
                  title: t('Actions'),
                  width: '40%',
                  cell: ([tag, hash]) => (
                    <div className="cluster">
                      <Button
                        variant="outline"
                        size="sm"
                        disabled={locked}
                        onClick={() => act({ type: 'assign', tag, hash })}
                      >
                        {t('Move tag')}
                      </Button>
                      {tag !== 'latest' && (
                        <Button
                          variant="link"
                          size="sm"
                          disabled={locked}
                          onClick={() => act({ type: 'untag', tag, hash })}
                        >
                          {t('Remove tag')}
                        </Button>
                      )}
                    </div>
                  ),
                },
              ]}
            />
          </section>
          <div className="form-bar">
            <Button variant="outline" disabled={locked} onClick={() => act({ type: 'remove' })}>
              <Trash2 aria-hidden />
              {t('Delete module')}
            </Button>
          </div>
          {task && (
            <RevisionAction
              item={item}
              task={task}
              close={() => act(undefined)}
              removed={() => {
                act(undefined);
                router.replace('/library');
              }}
            />
          )}
        </>
      )}
    </div>
  );
}

export function Library() {
  const access = useAccess();
  const params = useSearchParams();
  const router = useRouter();
  const identifier = params.get('module');
  const usage = params.get('usage');
  const [panel, show] = useState<Panel>();
  // The library stays mounted between the catalog and revision URLs.
  // A late preview belongs to its original target, not a return visit.
  const [screen, setScreen] = useState({ identifier, usage });
  if (screen.identifier !== identifier || screen.usage !== usage) {
    setScreen({ identifier, usage });
    show(undefined);
  }
  const [staged, setStaged] = useState<StrategyModuleResolution>();
  // The submitter can disappear with the empty library or the pending
  // revision. Cancels keep the native dialog's original focus return.
  const nextFocus = useRef<string | null>(null);
  useEffect(() => {
    if (identifier || panel || !nextFocus.current) return;
    const target =
      document.getElementById(nextFocus.current) ?? document.getElementById('refresh-catalog');
    nextFocus.current = null;
    target?.focus();
  }, [identifier, panel]);
  if (
    panel?.type === 'editor' &&
    panel.editing?.restricted &&
    panel.editing.accessRevision !== access.revision
  )
    show(undefined);
  function close() {
    show(undefined);
    if (usage) router.replace('/library', { scroll: false });
  }
  const visible = panel ?? (usage ? { type: 'usage' as const, value: usage } : undefined);
  return (
    <>
      {identifier ? (
        <ModuleDetail key={identifier} identifier={identifier} show={show} />
      ) : (
        <Catalog show={show} staged={staged} />
      )}
      {visible?.type === 'editor' && (
        <ModuleEditor
          editing={visible.editing}
          close={close}
          staged={(value) => {
            nextFocus.current = catalogId('review', value.name);
            setStaged(value);
            show(undefined);
            if (identifier) router.push('/library');
          }}
        />
      )}
      {visible?.type === 'source' && (
        <SourceView
          key={access.revision}
          source={visible.value}
          close={close}
          edit={(editing) => show({ type: 'editor', editing })}
        />
      )}
      {visible?.type === 'usage' && (
        <Usage key={visible.value} selector={visible.value} close={close} />
      )}
      {visible?.type === 'refresh' && (
        <RefreshRuntime
          preset={visible.preset}
          close={(refreshed) => {
            if (refreshed && visible.preset && !identifier)
              nextFocus.current = catalogId('module', visible.preset);
            setStaged(undefined);
            close();
          }}
        />
      )}
    </>
  );
}
