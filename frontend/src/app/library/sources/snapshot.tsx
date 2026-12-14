'use client';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import { useContextHold } from '@/components/context-status';
import { useMemo, useState } from 'react';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useLocale } from '@/components/providers/locale-provider';
import { Button } from '@/components/ui/button';
import {
  Heading,
  QueryNotice,
  Refresh,
  Notice,
  Empty,
  Failure,
  CopyButton,
  Digest,
} from '@/components/feedback';
import { Field, CheckField } from '@/components/fields';
import { Status } from '@/components/states';
import { Records } from '@/components/records';
import { Modal } from '@/components/modal';
import { CodeViewer } from '@/components/code';
import { useReviewRegistration, useSourceScript, useSourceSnapshot } from '@/lib/hooks/use-sources';
import type { SourceOffer, SourceReview, SourceSnapshot } from '@/lib/types';
import type { ReviewedRegistration } from '@/lib/api/sources';
import { resourceLabel, shortHash } from '@/lib/display';
import { SourceFacts, SyncButton } from './subscription';
import { RegistrationDialog } from './review';

function ReadScript({
  snapshot,
  row,
  close,
}: {
  snapshot: SourceSnapshot;
  row: SourceOffer;
  close: () => void;
}) {
  const { t } = useLocale();
  const query = useSourceScript(snapshot.source.id, snapshot.source.commit!, row);
  return (
    <Modal
      title={t('Source: {file}', { file: row.name + '.js' })}
      size="wide"
      onClose={close}
      footer={query.data && <CopyButton label={t('Copy source')} value={query.data} />}
    >
      <Digest value={row.hash} full />
      <QueryNotice query={query} label={t('Source script')} />
      {query.data && (
        <CodeViewer
          label={t('JavaScript source')}
          language="javascript"
          value={query.data}
          height="55dvh"
        />
      )}
    </Modal>
  );
}

function available(row: SourceOffer) {
  return row.compatible && !row.conflict;
}
function toggle(items: Set<string>, value: string, include: boolean) {
  const next = new Set(items);
  if (include) next.add(value);
  else next.delete(value);
  return next;
}

function Selection({
  snapshot,
  disabled,
  review,
  clearReceipt,
}: {
  clearReceipt: () => void;
  snapshot: SourceSnapshot;
  disabled: boolean;
  review: (result: ReviewedRegistration) => void;
}) {
  const { t } = useLocale();
  const [query, filter] = useState('');
  const [checked, select] = useState(new Set<string>());
  const [move, setMove] = useState(new Set<string>());
  const [reading, read] = useState<SourceOffer>();
  const scope = useReviewScope();
  const prepare = useReviewRegistration();
  const rows = snapshot.revisions;
  const latest = useMemo(
    () => new Map(rows.filter((r) => r.aliases.includes('latest')).map((r) => [r.name, r])),
    [rows],
  );
  const term = query.trim().toLowerCase();
  const matches = useMemo(
    () =>
      term
        ? rows.filter((r) =>
            [r.name, r.tag, r.hash, ...r.aliases].some((value) =>
              value.toLowerCase().includes(term),
            ),
          )
        : rows,
    [term, rows],
  );
  const selection = rows.filter((r) => checked.has(r.hash));
  const required = [...new Set(selection.map((r) => r.name))]
    .map((name) => latest.get(name)!)
    .filter((row) => !row.latestHash && !checked.has(row.hash));
  const movable = selection.filter(
    (r) => r.aliases.includes('latest') && r.latestHash && r.latestHash !== r.hash,
  );
  const busy = prepare.isPending;
  const locked = busy || disabled;
  const hold = useContextHold();
  const canReview = !hold && !locked && selection.length > 0 && required.length === 0;
  function choose(row: SourceOffer, include: boolean) {
    if (!available(row)) return;
    select(toggle(checked, row.hash, include));
    if (!include && row.aliases.includes('latest')) setMove(toggle(move, row.name, false));
    prepare.reset();
  }
  function include(rows: SourceOffer[]) {
    select(new Set([...checked, ...rows.filter(available).map((r) => r.hash)]));
    prepare.reset();
  }
  function begin() {
    if (!canReview) return;
    clearReceipt();
    prepare.mutate(
      {
        beforeSend: scope.capture().beforeSend,
        snapshot,
        selection,
        moveLatest: movable.filter((r) => move.has(r.name)).map((r) => r.name),
      },
      { onSuccess: review },
    );
  }
  const action = (
    <Button disabled={!canReview} onClick={begin}>
      {t(busy ? 'Preparing review…' : 'Review registration')}
    </Button>
  );
  const selected = <span role="status">{t('{count} selected', { count: selection.length })}</span>;
  return (
    <section className="sheet stack">
      <div className="inset stack pb-0">
        <div className="between">
          <h2>{t('Source revisions')}</h2>
          <span className="label">
            {t('Supported contracts: {versions}', { versions: snapshot.contracts.join(', ') })}
          </span>
        </div>
        <div className="filter-row">
          <Field
            type="search"
            label={t('Filter by strategy, alias or hash')}
            value={query}
            onChange={(event) => filter(event.target.value)}
          />
          <Button
            variant="outline"
            disabled={locked || !matches.some((r) => available(r) && !checked.has(r.hash))}
            onClick={() => include(matches)}
          >
            {t(term ? 'Select all matching revisions' : 'Select available')}
          </Button>
          <Button
            variant="ghost"
            disabled={busy || !selection.length}
            onClick={() => {
              select(new Set());
              setMove(new Set());
              prepare.reset();
            }}
          >
            {t('Clear selection')}
          </Button>
        </div>
        {required.length > 0 && (
          <Notice tone="warning" announce>
            <p>
              {t('First registration must include the source latest for: {names}.', {
                names: required.map((r) => resourceLabel(r.name)).join(', '),
              })}
            </p>
            {required.every(available) ? (
              <div>
                <Button disabled={locked} variant="outline" onClick={() => include(required)}>
                  {t('Include required latest')}
                </Button>
              </div>
            ) : (
              <p>{t('The source latest is incompatible. Select a different snapshot.')}</p>
            )}
          </Notice>
        )}
        {movable.length > 0 && (
          <fieldset className="stack-sm" disabled={locked}>
            <legend>{t('Existing aliases')}</legend>
            {movable.map((r) => (
              <div className="between" key={r.hash}>
                <CheckField
                  checked={move.has(r.name)}
                  onChange={(e) => {
                    setMove(toggle(move, r.name, e.target.checked));
                    prepare.reset();
                  }}
                  label={t('Move latest for {name}', { name: resourceLabel(r.name) })}
                />
                <span className="cluster">
                  <Digest value={r.latestHash!} /> → <Digest value={r.hash} />
                </span>
              </div>
            ))}
          </fieldset>
        )}
        <Failure error={prepare.error} />
        <div className="between">
          {selected}
          {action}
        </div>
      </div>
      <Records
        key={term}
        label={t('Source revisions')}
        items={matches}
        identify={(r) => r.hash}
        pageSize={25}
        empty={<Empty title={t('No matches')} />}
        columns={[
          {
            title: t('Strategy'),
            sort: (r) => r.name,
            width: '27%',
            cell: (r) => (
              <CheckField
                checked={checked.has(r.hash)}
                disabled={locked || !available(r)}
                onChange={(event) => choose(r, event.target.checked)}
                aria-label={t('Select {name} · {tag} · {hash}', {
                  name: r.name,
                  tag: r.tag,
                  hash: shortHash(r.hash),
                })}
                label={
                  <span className="stack-sm">
                    <strong>
                      <bdi>{resourceLabel(r.name)}</bdi>
                    </strong>
                    <code>{resourceLabel(r.tag)}</code>
                  </span>
                }
              />
            ),
          },
          {
            title: t('Source aliases'),
            width: '19%',
            cell: (r) =>
              r.aliases.length ? (
                <div className="cluster">
                  {r.aliases.map((alias) => (
                    <code className="tag" key={alias}>
                      {resourceLabel(alias)}
                    </code>
                  ))}
                </div>
              ) : (
                <span className="hint">{t('None')}</span>
              ),
          },
          {
            title: t('Revision'),
            width: '23%',
            cell: (r) => (
              <div className="stack-sm">
                <Digest value={r.hash} />
                <span className="hint">{t('Contract {version}', { version: r.contract })}</span>
              </div>
            ),
          },
          {
            title: t('Status'),
            width: '17%',
            cell: (r) => (
              <div className="stack-sm">
                {!r.compatible && <Status tone="warn">{t('Not compatible')}</Status>}
                {r.registeredContract && r.registeredContract !== r.contract && (
                  <p>
                    {t('Already pinned to contract {version}. Use a different revision.', {
                      version: r.registeredContract,
                    })}
                  </p>
                )}
                {r.conflict && (
                  <>
                    <Status tone="alert">{t('Name conflict')}</Status>
                    <p>{t('Claimed by {name}', { name: r.conflict.name })}</p>
                    <code>
                      {r.conflict.repositoryUrl} {r.conflict.ref}
                    </code>
                  </>
                )}
                {r.registered ? (
                  <Status tone="ok">{t('Registered')}</Status>
                ) : (
                  available(r) && <Status tone="info">{t('Available')}</Status>
                )}
              </div>
            ),
          },
          {
            title: t('Inspect revision'),
            cell: (r) => (
              <Button
                variant="link"
                size="sm"
                onClick={() => read(r)}
                aria-label={t('View source') + ' · ' + r.name + ' · ' + shortHash(r.hash)}
              >
                {t('View source')}
              </Button>
            ),
          },
        ]}
      />
      {matches.length > 5 && selection.length > 0 && (
        <div className="between inset pt-0">
          <span>{t('{count} selected', { count: selection.length })}</span>
          {action}
        </div>
      )}
      {reading && <ReadScript snapshot={snapshot} row={reading} close={() => read(undefined)} />}
    </section>
  );
}

export function Snapshot({ id }: { id: string }) {
  const { t, problem } = useLocale();
  const data = useSourceSnapshot(id);
  const [review, setReview] = useState<ReviewedRegistration>();
  const [receipt, done] = useState<SourceReview>();
  const view = data.data,
    source = view?.source;
  const blocked = !!data.error || data.fetchStatus === 'paused';
  return (
    <>
      <Heading
        title={source?.name || t('Source snapshot')}
        back={['/library/sources', t('Git sources')]}
        subtitle={t(
          'Check the commit and inspect scripts before registering them. Syncing alone does not load code.',
        )}
      >
        <Refresh queries={[data]} label={t('Reload snapshot')} />
        {source && <SyncButton source={source} disabled={blocked || !!review} />}
      </Heading>
      <QueryNotice query={data} label={t('Source snapshot')} />
      {receipt &&
        source?.syncRevision === receipt.source.syncRevision &&
        source.commit === receipt.source.commit &&
        view?.registryRevision === receipt.nextRegistryRevision &&
        !blocked && (
          <Notice title={t('Revisions registered')} tone="success" announce>
            <p>
              {t(
                'Refresh the runtime separately to load them. Existing instances keep their current pins until then.',
              )}
            </p>
            <div className="cluster">
              <Link href="/library">{t('Return to library')}</Link>
              <Digest value={receipt.source.commit!} />
              {receipt.revisions.map((r) => (
                <code key={r.hash}>
                  {resourceLabel(r.name)} · {shortHash(r.hash)}
                </code>
              ))}
            </div>
          </Notice>
        )}
      {source && view && (
        <>
          <section className="sheet inset stack-sm">
            <SourceFacts source={source} />
            {source.syncError && (
              <Notice tone="warning" title={t('Sync failed')} announce>
                <p>{problem(source.syncError)}</p>
                {source.commit && (
                  <p>
                    {t(
                      'The last successful snapshot is still available. Check its commit before registering.',
                    )}
                  </p>
                )}
              </Notice>
            )}
          </section>
          {view.revisions.length ? (
            <Selection
              key={source.syncRevision + ':' + view.registryRevision}
              disabled={blocked}
              snapshot={view}
              review={setReview}
              clearReceipt={() => done(undefined)}
            />
          ) : (
            <Empty
              title={t(
                source.commit
                  ? 'This snapshot contains no revisions.'
                  : 'Sync this source to read the first snapshot.',
              )}
            />
          )}
        </>
      )}
      {review && (
        <RegistrationDialog review={review} close={() => setReview(undefined)} done={done} />
      )}
    </>
  );
}
