'use client';
import { useState } from 'react';
import { useSearchParams } from 'next/navigation';
import { KeyRound, Plus, Trash2 } from 'lucide-react';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useAccess } from '@/components/access';
import { useLocale } from '@/components/providers/locale-provider';
import { Button } from '@/components/ui/button';
import {
  Heading,
  QueryNotice,
  Refresh,
  Notice,
  Empty,
  Timestamp,
  Digest,
} from '@/components/feedback';
import { Status } from '@/components/states';
import { Records } from '@/components/records';
import { useSources } from '@/lib/hooks/use-sources';
import type { StrategySource } from '@/lib/types';
import { AddSource, RemoveSource, SyncButton } from './subscription';
import { Snapshot } from './snapshot';

const href = (row: StrategySource) => '/library/sources?' + new URLSearchParams({ source: row.id });

function Directory() {
  const { t, problem } = useLocale();
  const list = useSources();
  const [adding, add] = useState(false);
  const [target, remove] = useState<StrategySource>();
  const [created, added] = useState<string>();
  const extra = list.data?.sources.find((s) => s.id === created && !s.syncRevision);
  const locked = !!list.error || list.fetchStatus === 'paused';
  return (
    <>
      <Heading title={t('Git strategy sources')} back={['/library', t('Strategy library')]}>
        <Refresh queries={[list]} label={t('Reload sources')} />
        <Button onClick={() => add(true)}>
          <Plus aria-hidden />
          {t('Add source')}
        </Button>
      </Heading>
      <QueryNotice query={list} label={t('Strategy sources')} />
      {extra && (
        <Notice tone="success" title={t('Source added')} announce>
          <p>{t('Check the repository and ref, then sync to read its first snapshot.')}</p>
        </Notice>
      )}
      {list.data && (
        <section className="sheet stack">
          <div className="inset section-head pb-0">
            <h2>{t('{count} sources', { count: list.data.sources.length })}</h2>
            <span className="label">
              {t('Supported contracts: {versions}', { versions: list.data.contracts.join(', ') })}
            </span>
          </div>
          <Records
            label={t('Strategy sources')}
            items={list.data.sources}
            pageSize={10}
            identify={(row) => row.id}
            empty={
              <Empty title={t('No Git sources')}>
                <p>
                  {t(
                    'Add the official repository or another source. You can inspect its scripts before registration.',
                  )}
                </p>
              </Empty>
            }
            columns={[
              {
                title: t('Repository'),
                width: '28%',
                sort: (s) => s.name || s.repositoryUrl,
                cell: (s) => (
                  <div className="stack-sm">
                    {s.name && (
                      <Link href={href(s)}>
                        <bdi>{s.name}</bdi>
                      </Link>
                    )}
                    <code dir="ltr">{s.repositoryUrl}</code>
                    <span className="hint">
                      {t('Git ref')} · <bdi>{s.ref}</bdi>
                    </span>
                  </div>
                ),
              },
              {
                title: t('Last successful sync'),
                width: '25%',
                cell: (s) =>
                  s.commit ? (
                    <div className="stack-sm">
                      <Timestamp value={s.syncedAt} />
                      <Digest value={s.commit} />
                    </div>
                  ) : (
                    <span className="hint">{s.syncError ? t('No successful sync') : '—'}</span>
                  ),
              },
              {
                title: t('Status'),
                width: '17%',
                cell: (s) =>
                  s.syncError ? (
                    <div role="status" className="stack-sm">
                      <Status tone="alert">{t('Sync failed')}</Status>
                      <p>{problem(s.syncError)}</p>
                    </div>
                  ) : s.commit ? (
                    <Status tone="ok">{t('Snapshot available')}</Status>
                  ) : (
                    <Status tone="info">{t('Not synced')}</Status>
                  ),
              },
              {
                title: t('Actions'),
                cell: (s) => (
                  <div className="cluster">
                    <SyncButton source={s} disabled={locked} />
                    {s.commit && (
                      <Button asChild variant="link">
                        <Link href={href(s)} aria-label={t('Browse {name}', { name: s.name! })}>
                          {t('Browse snapshot')}
                        </Link>
                      </Button>
                    )}
                    <Button
                      variant="ghost"
                      size="icon"
                      title={t('Remove source')}
                      aria-label={t('Remove {name}', { name: s.name || s.repositoryUrl })}
                      disabled={locked}
                      onClick={() => remove(s)}
                    >
                      <Trash2 aria-hidden />
                    </Button>
                  </div>
                ),
              },
            ]}
          />
        </section>
      )}
      {adding && (
        <AddSource
          close={() => add(false)}
          done={(source) => {
            added(source.id);
            add(false);
          }}
        />
      )}
      {target && <RemoveSource source={target} close={() => remove(undefined)} />}
    </>
  );
}

export function Sources() {
  const { t } = useLocale();
  const access = useAccess();
  const id = useSearchParams().get('source');
  return (
    <div className="page-main">
      {!access.hasToken ? (
        <>
          <Heading title={t('Git strategy sources')} back={['/library', t('Strategy library')]} />
          <section className="sheet inset stack">
            <h2>{t('Gateway access')}</h2>
            <p className="measure">
              {t(
                'Enter the gateway token to manage sources and inspect private scripts. Git credentials stay on the gateway.',
              )}
            </p>
            <div>
              <Button onClick={access.open}>
                <KeyRound aria-hidden />
                {t('Open Access')}
              </Button>
            </div>
          </section>
        </>
      ) : id ? (
        <Snapshot key={id + ':' + access.revision} id={id} />
      ) : (
        <Directory key={access.revision} />
      )}
    </div>
  );
}
