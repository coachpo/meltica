'use client';
import { resourceLabel } from '@/lib/display';
import { beginReview } from '@/lib/api/control';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import { useLocale } from '@/components/providers/locale-provider';

import { useId, useLayoutEffect, useRef, useState } from 'react';
import { fetchInstances } from '@/lib/api/instances';
import { fetchStrategyModules, exportStrategyRegistry } from '@/lib/api/strategies';
import { useRefreshStrategiesMutation } from '@/lib/hooks/use-strategies';
import { StrategyValidationError } from '@/lib/api/errors';
import type { StrategyRegistryExport, InstanceSummary, StrategyRefreshResponse } from '@/lib/types';
import { Button } from '@/components/ui/button';
import { Label } from '@/components/ui/label';
import { Modal } from '@/components/modal';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { Digest, Empty, Failure, Notice } from '@/components/feedback';
import { Records } from '@/components/records';
import { resultLabels, refreshFailure } from './refresh-outcome';
import { CatalogDelta } from './catalog-delta';
import { Diagnostics } from './editor';
import { InstanceState, TradingMode, SelectorLabel } from '@/components/states';
import {
  type RefreshScope,
  affected,
  refreshTargets,
  scopeKey,
  previewStaged,
  proposedPin,
  reviewedOutcomes,
} from './revisions';

export function Scope({ items }: { items: InstanceSummary[] }) {
  const { t } = useLocale();

  const running = items.filter((item) => item.running);
  return (
    <div className="stack-sm">
      <strong>{t('Matching instances ({count})', { count: items.length })}</strong>
      <p>{items.map((item) => resourceLabel(item.id)).join(', ') || t('None')}</p>
      <p className="hint">
        {t('{running} running · {live} running with live orders enabled', {
          running: running.length,
          live: running.filter((i) => !i.dryRun).length,
        })}
      </p>
    </div>
  );
}

function Results({ result }: { result: StrategyRefreshResponse }) {
  const { t } = useLocale();

  return (
    <div className="stack">
      <Notice title={t('Runtime refreshed')} tone="success" announce>
        {t('The catalog was reloaded. These are the individual instance outcomes.')}
      </Notice>
      <Records
        label={t('Refresh results')}
        items={result.results}
        identify={(item) =>
          JSON.stringify([item.selector, item.reason === 'unmatched' ? null : item.instances[0]])
        }
        empty={<Empty title={t('No instances to refresh')} />}
        pageSize={25}
        columns={[
          { title: t('Selector'), cell: (item) => <code>{item.selector}</code> },
          {
            title: t('Instance'),
            cell: (item) =>
              item.reason === 'unmatched' ? t('None') : resourceLabel(item.instances[0]),
          },
          {
            title: t('Previous hash'),
            cell: (item) =>
              item.reason !== 'unmatched' ? <Digest value={item.previousHash} /> : t('None'),
          },
          {
            title: t('New hash'),
            cell: (item) =>
              item.reason !== 'unmatched' ? <Digest value={item.hash} /> : t('None'),
          },
          { title: t('Outcome'), cell: (item) => t(resultLabels[item.reason]) },
        ]}
      />
    </div>
  );
}

interface RefreshReview {
  registryRevision: string;
  revision: string;
  registry: StrategyRegistryExport['registry'];
  changes: ReturnType<typeof previewStaged>;
  target?: RefreshScope;
  items: InstanceSummary[];
}

export function CatalogImpact({ changes }: { changes: RefreshReview['changes'] }) {
  const { t } = useLocale();
  if (!changes.length) return null;
  return (
    <section role="group" aria-label={t('Catalog changes')} className="stack-sm">
      <strong>{t('Full catalog reload')}</strong>
      <p className="hint">
        {t('All staged modules reload. Only the matching instances below can switch versions.')}
      </p>
      <ul className="divide">
        {changes.map((change) => (
          <li key={change.name} className="py-2 stack-sm">
            <CatalogDelta change={change} full />
          </li>
        ))}
      </ul>
    </section>
  );
}

function RefreshImpact({ review }: { review: RefreshReview }) {
  const { changes, items, registry } = review;
  return (
    <div className="stack">
      <CatalogImpact changes={changes} />
      <PinImpact
        items={items}
        resolve={(i) => {
          const hash = proposedPin(i, registry);
          return hash ? { hash, tag: registry[i.strategyIdentifier].hashes[hash].tag } : undefined;
        }}
      />
    </div>
  );
}

export function PinImpact({
  items,
  resolve,
}: {
  items: InstanceSummary[];
  resolve: (item: InstanceSummary) => { hash: string; tag?: string } | undefined;
}) {
  const { t } = useLocale();
  const running = items.filter((i) => i.running);
  return (
    <section className="stack-sm">
      <strong>{t('Matching instances ({count})', { count: items.length })}</strong>
      <span className="hint">
        {t('{running} running · {live} running with live orders enabled', {
          running: running.length,
          live: running.filter((i) => !i.dryRun).length,
        })}
      </span>
      <ul className="divide">
        {items.map((item) => {
          const target = resolve(item);
          const next = target?.hash;
          const keep = next === item.strategyHash && target?.tag === item.strategyTag;
          return (
            <li key={item.originId} className="py-3">
              <div role="group" aria-label={resourceLabel(item.id)} className="stack-sm">
                <div className="between">
                  <strong>{resourceLabel(item.id)}</strong>
                  <div className="cluster">
                    <TradingMode dryRun={item.dryRun} />
                    <InstanceState running={item.running} pendingStop={item.pendingStop} />
                  </div>
                </div>
                <div className="cluster hint">
                  <SelectorLabel item={item} /> · {item.providers.join(', ')} ·{' '}
                  {item.aggregatedSymbols.join(', ')}
                </div>
                <p className={keep ? 'hint' : 'warning'}>
                  {t(
                    !next
                      ? item.running
                        ? 'Missing selector · stop'
                        : 'Missing selector · stay stopped'
                      : keep
                        ? 'Pin unchanged'
                        : item.running
                          ? 'Restart on the new revision'
                          : 'Save the new pin, stay stopped',
                  )}
                </p>
                <div>
                  <span className="hint">{t('Current pin')}</span>
                  <Digest value={item.strategyHash} full />
                </div>
                {next && !keep && (
                  <div>
                    <span className="hint">{t('Proposed pin')}</span>
                    <Digest value={next} full />
                  </div>
                )}
              </div>
            </li>
          );
        })}
      </ul>
    </section>
  );
}
export function RefreshRuntime({
  preset = '',
  close: dismiss,
}: {
  preset?: string;
  close: (refreshed: boolean) => void;
}) {
  const { t, label } = useLocale();
  const first = useId(),
    second = useId();
  const [whole, setWhole] = useState(false);
  const [selectors, changeSelectors] = useState(preset);
  const [hashes, changeHashes] = useState('');
  const [issue, setIssue] = useState<string | { error: unknown }>();
  const [review, setReview] = useState<RefreshReview>();
  const [loading, setLoading] = useState(false);
  const preparation = useReviewScope();
  const mutation = useRefreshStrategiesMutation();
  const close = () => dismiss(mutation.isSuccess);
  const busy = mutation.isPending || loading;
  const action = typeof issue === 'object' ? t('Retry request') : t('Review refresh');
  const feedback = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (issue) feedback.current?.scrollIntoView({ block: 'nearest' });
  }, [issue]);

  // Only the two explicit reads below establish and verify the scope. A
  // live subscription would also hold up the receipt on post-write refetch.
  async function prepare() {
    setIssue(undefined);
    let target: RefreshScope | undefined;
    try {
      if (!whole) target = refreshTargets(selectors, hashes, preset);
    } catch (error) {
      setIssue((error as Error).message);
      return;
    }
    setLoading(true);
    try {
      const { beforeSend: currentScreen } = preparation.capture();
      const revision = await beginReview();
      const [current, reg, loaded] = await Promise.all([
        fetchInstances(),
        exportStrategyRegistry(),
        fetchStrategyModules(),
      ]);
      currentScreen();
      setReview({
        revision,
        target,
        registry: reg.registry,
        registryRevision: reg.registryRevision,
        changes: previewStaged(reg, loaded.modules),
        items: affected(current, target),
      });
    } catch (error) {
      setIssue({ error });
    } finally {
      setLoading(false);
    }
  }
  return (
    <>
      <Modal
        title={mutation.data ? t('Refresh results') : t('Refresh runtime')}
        size="wide"
        onClose={close}
        busy={busy}
        footer={
          mutation.data ? (
            <Button onClick={close}>{t('Done')}</Button>
          ) : (
            <>
              <Button variant="outline" disabled={busy} onClick={close}>
                {t('Cancel')}
              </Button>
              <Button onClick={prepare} disabled={busy}>
                {loading ? t('Reading instances…') : action}
              </Button>
            </>
          )
        }
      >
        {mutation.data ? (
          <Results result={mutation.data} />
        ) : (
          <>
            <p>
              {t(
                'Every refresh reloads the full catalog. Choose which existing instances should follow their selectors.',
              )}
            </p>
            <fieldset disabled={busy} className="fields">
              <legend>{t('Instance scope')}</legend>
              <div className="segments">
                <label>
                  <input
                    className="sr-only"
                    type="radio"
                    name="scope"
                    checked={!whole}
                    onChange={() => {
                      setWhole(false);
                      setIssue(undefined);
                    }}
                  />
                  {t('Selected targets')}
                </label>
                <label>
                  <input
                    className="sr-only"
                    type="radio"
                    name="scope"
                    checked={whole}
                    onChange={() => {
                      setWhole(true);
                      setIssue(undefined);
                    }}
                  />
                  {t('All instances')}
                </label>
              </div>
              {whole ? (
                <Notice tone="warning">
                  {t(
                    'This checks every running and stopped instance. A missing selector stops its instance.',
                  )}
                </Notice>
              ) : (
                <>
                  <div className="form-grid">
                    <div className="field">
                      <Label htmlFor={first}>{t('Strategy selectors')}</Label>
                      <textarea
                        rows={3}
                        id={first}
                        value={selectors}
                        spellCheck={false}
                        aria-describedby={first + '-help'}
                        onChange={(event) => {
                          changeSelectors(event.target.value);
                          setIssue(undefined);
                        }}
                      />
                      <p id={first + '-help'} className="hint">
                        {t(
                          'A name targets every instance of that strategy. Use name:tag or name@hash to narrow the scope.',
                        )}
                      </p>
                    </div>
                    <div className="field">
                      <Label htmlFor={second}>{t('Current revision hashes')}</Label>
                      <textarea
                        rows={3}
                        id={second}
                        value={hashes}
                        spellCheck={false}
                        aria-describedby={second + '-help'}
                        onChange={(event) => {
                          changeHashes(event.target.value);
                          setIssue(undefined);
                        }}
                      />
                      <p id={second + '-help'} className="hint">
                        {t(
                          'Match current instance pins by SHA-256. Separate entries with commas or new lines.',
                        )}
                      </p>
                    </div>
                  </div>
                  <div>
                    <Button
                      variant="link"
                      onClick={() => {
                        changeSelectors('');
                        changeHashes('');
                        setIssue(undefined);
                      }}
                    >
                      {t('Clear targets')}
                    </Button>
                  </div>
                </>
              )}
            </fieldset>
            {issue && (
              <div ref={feedback}>
                {typeof issue === 'string' ? (
                  <p role="alert" className="danger">
                    {label(issue)}
                  </p>
                ) : (
                  <Failure error={issue.error} title={t('Cannot verify the refresh scope')} />
                )}
              </div>
            )}
            {mutation.error instanceof StrategyValidationError ? (
              <Diagnostics items={mutation.error.diagnostics} />
            ) : (
              (refreshFailure(mutation.error) ?? <Failure error={mutation.error} write />)
            )}
          </>
        )}
      </Modal>
      {review && (
        <ConfirmDialog
          configWrite
          size="wide"
          title={t('Confirm runtime refresh')}
          renderFailure={refreshFailure}
          expireOnConflict
          action={t('Refresh runtime')}
          summary={
            !review.target
              ? t('Check every instance against the refreshed catalog.')
              : t('Reload the catalog and update only matching instances.')
          }
          onClose={() => setReview(undefined)}
          onConfirm={async (beforeSend) => {
            const [current, reg] = await Promise.all([fetchInstances(), exportStrategyRegistry()]);
            if (
              scopeKey(affected(current, review.target)) !== scopeKey(review.items) ||
              reg.registryRevision !== review.registryRevision
            )
              throw new Error(
                t('The registry or its dependencies changed. Reopen this action after refreshing.'),
              );
            beforeSend();
            return mutation.mutateAsync({
              beforeSend,
              input: { ...review.target, registryRevision: review.registryRevision },
              revision: review.revision,
              reviewed: reviewedOutcomes(review.items, review.registry, review.target),
            });
          }}
        >
          {review.target && (
            <code>
              {JSON.stringify([
                ...(review.target.strategies ?? []),
                ...(review.target.hashes ?? []),
              ])}
            </code>
          )}
          <RefreshImpact review={review} />
          {review.items.some((i) => i.openOrders > 0) && (
            <Notice tone="warning">
              {t(
                'Open orders keep their owner and exposure. Deletion or a change of strategy, resolved hash or trading scope isolates late fills. After a settings-only edit, the same instance can still receive them when running.',
              )}
            </Notice>
          )}
          <p className="hint">
            {t(
              'Running instances restart when their revision changes. Explicit hash pins do not follow latest. If a refresh fails, check individual pins before retrying.',
            )}
          </p>
        </ConfirmDialog>
      )}
    </>
  );
}
