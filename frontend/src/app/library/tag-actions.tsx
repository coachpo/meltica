'use client';
import { useControlReview } from '@/lib/hooks/use-control-review';
import { useLocale } from '@/components/providers/locale-provider';

import { fetchInstances } from '@/lib/api/instances';
import { Button } from '@/components/ui/button';
import { Modal } from '@/components/modal';
import {
  IncompleteCleanup,
  exportStrategyRegistry,
  fetchStrategyModules,
} from '@/lib/api/strategies';
import { useState } from 'react';
import type { StrategyModuleSummary } from '@/lib/types';
import {
  useAssignStrategyTagMutation,
  useDeleteStrategyModuleMutation,
  useDeleteStrategyTagMutation,
} from '@/lib/hooks/use-strategies';
import { shortHash, resourceLabel } from '@/lib/display';
import { CheckField, Field, SelectField } from '@/components/fields';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { Digest, Notice, QueryNotice } from '@/components/feedback';
import { isStrategyPart, validAlias } from '@/lib/strategy-selector';
import { affected, matchesRegistry, previewStaged, reviewedOutcomes, scopeKey } from './revisions';
import { RemovalImpact } from './removal';
import { refreshFailure } from './refresh-outcome';
import { Scope, PinImpact, CatalogImpact } from './refresh';

export type RevisionTask =
  | { type: 'assign'; hash: string; tag?: string }
  | { type: 'untag'; tag: string; hash: string }
  | { type: 'remove'; hash?: string };

export function RevisionAction({
  task,
  item: initial,
  close,
  removed,
}: {
  task: RevisionTask;
  item: StrategyModuleSummary;
  close: () => void;
  removed: () => void;
}) {
  const { t } = useLocale();

  const [item] = useState(initial);
  const assign = useAssignStrategyTagMutation();
  const untag = useDeleteStrategyTagMutation();
  const remove = useDeleteStrategyModuleMutation();
  const instances = useControlReview(async () => {
    const [current, registry, loaded] = await Promise.all([
      fetchInstances(),
      exportStrategyRegistry(),
      task.type === 'assign' ? fetchStrategyModules() : undefined,
    ]);
    if (!matchesRegistry(registry, item))
      throw new Error(
        'The registry or its dependencies changed. Reopen this action after refreshing.',
      );
    return {
      current,
      registryRevision: registry.registryRevision,
      changes: loaded ? previewStaged(registry, loaded.modules) : [],
    };
  });
  const [tag, setTag] = useState(task.type === 'remove' ? '' : (task.tag ?? ''));
  const [hash, setHash] = useState(task.hash ?? '');
  const [refresh, setRefresh] = useState(true);
  const [orphan, allowOrphan] = useState(false);
  const name = item.name;
  const selector = name + ':' + tag;
  const original = Object.hasOwn(item.tagAliases, tag) ? item.tagAliases[tag] : undefined;
  const list = instances.data?.input.current ?? [];
  const scoped = (items: typeof list) =>
    task.type === 'remove'
      ? task.hash
        ? affected(items, {
            hashes: [task.hash],
            strategies: Object.entries(item.tagAliases)
              .filter(([, target]) => target === task.hash)
              .map(([alias]) => name + ':' + alias),
          })
        : items.filter((i) => i.strategyIdentifier === name)
      : affected(items, { strategies: [selector] });
  const affectedInstances = scoped(list);
  async function verify() {
    const [registry, current] = await Promise.all([exportStrategyRegistry(), fetchInstances()]);
    if (
      !matchesRegistry(registry, item) ||
      (task.type === 'assign' &&
        refresh &&
        registry.registryRevision !== instances.data?.input.registryRevision) ||
      scopeKey(scoped(current)) !== scopeKey(affectedInstances)
    )
      throw new Error(
        t('The registry or its dependencies changed. Reopen this action after refreshing.'),
      );
    return registry.registry;
  }
  const noData =
    instances.error || !instances.data || instances.fetchStatus === 'paused'
      ? t('Cannot confirm instance dependencies. Refresh and retry.')
      : undefined;
  const scope = (
    <>
      <QueryNotice query={instances} label={t('Instance dependencies')} />
      {instances.data && <Scope items={affectedInstances} />}
    </>
  );

  if (task.type === 'remove') {
    const target = task.hash ? name + '@' + task.hash : name;
    if (remove.error instanceof IncompleteCleanup) {
      return (
        <Modal
          title={t('Removed from registry, cleanup incomplete')}
          description={resourceLabel(name)}
          size="compact"
          onClose={removed}
          footer={
            <Button data-autofocus onClick={removed}>
              {t('Done')}
            </Button>
          }
        >
          <Notice tone="warning">
            {t(
              'Do not delete again. Check these files against the current registry before cleaning up the gateway directory.',
            )}
          </Notice>
          {remove.error.removal.remainingHashes.map((value) => (
            <Digest key={value} value={value} full />
          ))}
        </Modal>
      );
    }
    const reviewedHashes = task.hash ? [task.hash] : item.revisions.map((rev) => rev.hash);
    const pinned = affectedInstances.filter((i) => !task.hash || i.strategyHash === task.hash);
    const followers = affectedInstances.filter((i) => task.hash && i.strategyHash !== task.hash);
    const label = t(task.hash ? 'Delete revision' : 'Delete module');
    return (
      <ConfirmDialog
        configWrite
        title={label}
        action={label}
        expireOnConflict
        size="default"
        summary={resourceLabel(name)}
        blocked={
          noData ??
          (pinned.length
            ? t(
                'Even stopped instances keep their pins. The gateway rejects deletion while any pins remain.',
              )
            : undefined)
        }
        onClose={close}
        onConfirm={async (beforeSend) => {
          const revision = instances.data!.revision;
          await verify();
          beforeSend();
          return remove.mutateAsync({ input: target, revision, reviewedHashes, beforeSend });
        }}
        onSuccess={removed}
      >
        <QueryNotice query={instances} label={t('Instance dependencies')} />
        {pinned.length > 0 && <Scope items={pinned} />}
        <RemovalImpact item={item} hash={task.hash} followers={followers} />
      </ConfirmDialog>
    );
  }

  if (task.type === 'untag') {
    const last = Object.values(item.tagAliases).filter((value) => value === task.hash).length === 1;
    return (
      <ConfirmDialog
        configWrite
        title={t('Remove tag')}
        action={t('Remove tag')}
        summary={resourceLabel(selector)}
        blocked={
          noData ??
          (last && !orphan ? t('Removing this last tag requires explicit permission.') : undefined)
        }
        onClose={close}
        onConfirm={async (beforeSend) => {
          const revision = instances.data!.revision;
          await verify();
          beforeSend();
          return untag.mutateAsync({
            beforeSend,
            revision,
            strategy: name,
            tag,
            hash: task.hash,
            allowOrphan: orphan,
          });
        }}
      >
        <Digest value={task.hash} full />
        <p>
          {t(
            'Keep the source but remove this alias. Instances following it may stop at their next refresh.',
          )}
        </p>
        {scope}
        <CheckField
          checked={orphan}
          onChange={(e) => allowOrphan(e.target.checked)}
          label={t('Allow the revision to have no aliases')}
        />
      </ConfirmDialog>
    );
  }

  const label = t(
    task.tag === 'latest' ? 'Promote to latest' : task.tag ? 'Move tag' : 'Assign tag',
  );
  return (
    <ConfirmDialog
      configWrite
      title={label}
      action={label}
      expireOnConflict
      renderFailure={refreshFailure}
      size={
        refresh && (affectedInstances.length || instances.data?.input.changes.length)
          ? 'wide'
          : 'default'
      }
      summary={resourceLabel(name)}
      onClose={close}
      blocked={
        noData ??
        (tag === '__proto__'
          ? t('This name is reserved.')
          : !isStrategyPart(tag)
            ? t('Use a tag without surrounding whitespace, slashes, colons, @ or path segments.')
            : !validAlias(name, tag)
              ? t('This name and tag would be interpreted as a hash. Choose a different tag.')
              : !hash
                ? t('Select a revision.')
                : undefined)
      }
      onConfirm={async (beforeSend) => {
        const revision = instances.data!.revision;
        const registry = await verify();
        const current = registry[name];
        const proposed = { ...current, tags: { ...current.tags, [tag]: hash } };
        const outcomes = refresh
          ? reviewedOutcomes(affectedInstances, { [name]: proposed }, { strategies: [selector] })
          : [];
        beforeSend();
        return assign.mutateAsync({
          beforeSend,
          revision,
          strategy: name,
          tag,
          change: refresh
            ? { hash, refresh, registryRevision: instances.data!.input.registryRevision }
            : { hash, refresh },
          review: { previousHash: original ?? '', outcomes },
        });
      }}
    >
      <Field
        label={t('Tag')}
        value={tag}
        required
        disabled={!!task.tag || assign.isPending}
        onChange={(e) => setTag(e.target.value)}
      />
      <SelectField
        label={t('Target revision')}
        value={hash}
        disabled={assign.isPending}
        onChange={(e) => setHash(e.target.value)}
      >
        {item.revisions.map((rev) => (
          <option key={rev.hash} value={rev.hash}>
            {rev.tag ? resourceLabel(rev.tag) + ' · ' : ''}
            {shortHash(rev.hash)}
          </option>
        ))}
      </SelectField>
      {original && (
        <div>
          {t('Current target')} <Digest value={original} />
        </div>
      )}
      <div>
        {t('New target')} <Digest value={hash} full />
      </div>
      <CheckField
        checked={refresh}
        disabled={assign.isPending}
        onChange={(e) => setRefresh(e.target.checked)}
        label={t('Refresh matching instances now')}
      />
      {refresh && instances.data && <CatalogImpact changes={instances.data.input.changes} />}
      {tag &&
        (refresh && validAlias(name, tag) && hash ? (
          <>
            <QueryNotice query={instances} label={t('Instance dependencies')} />
            {instances.data && (
              <PinImpact
                items={affectedInstances}
                resolve={() => ({
                  hash,
                  tag: item.revisions.find((rev) => rev.hash === hash)?.tag,
                })}
              />
            )}
          </>
        ) : (
          scope
        ))}
      <Notice tone="warning">
        {refresh
          ? t(
              'A changed pin restarts a running instance. If refresh fails, the tag may already have moved.',
            )
          : t('Existing instances keep their pins. New instances can resolve the updated tag.')}
      </Notice>
    </ConfirmDialog>
  );
}
