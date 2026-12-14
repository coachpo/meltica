'use client';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import { useContextHold } from '@/components/context-status';
import { useId, useState, type FormEvent } from 'react';
import { RefreshCw } from 'lucide-react';
import { useLocale } from '@/components/providers/locale-provider';
import { Button } from '@/components/ui/button';
import { useToast } from '@/components/ui/toast-provider';
import { Field, focusInvalid } from '@/components/fields';
import { Digest, Failure, Timestamp, QueryNotice } from '@/components/feedback';
import { Facts } from '@/components/records';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { Modal } from '@/components/modal';
import { useAddSource, useRemoveSource, useSyncSource } from '@/lib/hooks/use-sources';
import { useControlReview } from '@/lib/hooks/use-control-review';
import { MissingOperationReceipt } from '@/lib/api/errors';
import { validRepository } from '@/lib/api/source-schemas';
import { listSources, sameSource } from '@/lib/api/sources';
import type { StrategySource } from '@/lib/types';
import { shortHash } from '@/lib/display';

const official = 'git@github.com:coachpo/meltica-strategies.git';

export function SourceFacts({ source }: { source: StrategySource }) {
  const { t } = useLocale();
  return (
    <Facts
      rows={[
        [
          t('Repository'),
          <code key="repository" dir="ltr">
            {source.repositoryUrl}
          </code>,
        ],
        [t('Git ref'), <code key="ref">{source.ref}</code>],
        ...(source.commit
          ? ([
              [t('Commit'), <Digest key="commit" value={source.commit} full />],
              [t('Last successful sync'), <Timestamp key="synced" value={source.syncedAt} />],
            ] as [string, React.ReactNode][])
          : []),
      ]}
    />
  );
}

export function AddSource({
  close,
  done,
}: {
  close: () => void;
  done: (source: StrategySource) => void;
}) {
  const { t } = useLocale();
  const id = useId();
  const [address, setAddress] = useState('');
  const [ref, setRef] = useState('');
  const [submitted, setSubmitted] = useState(false);
  const scope = useReviewScope();
  const add = useAddSource();
  const uncertain = add.error instanceof MissingOperationReceipt;
  const held = useContextHold();
  const disabled = add.isPending || uncertain || !!held;
  const invalid = !validRepository(address.trim());
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (disabled) return;
    setSubmitted(true);
    if (invalid) {
      focusInvalid(event.currentTarget);
      return;
    }
    add.mutate(
      {
        input: { repositoryUrl: address.trim(), ref: ref.trim() || undefined },
        beforeSend: scope.capture().beforeSend,
      },
      { onSuccess: done },
    );
  }
  return (
    <Modal
      title={t('Add a Git source')}
      onClose={close}
      busy={add.isPending}
      footer={
        <>
          <Button variant="outline" disabled={add.isPending} onClick={close}>
            {t('Cancel')}
          </Button>
          <Button type="submit" form={id} disabled={disabled}>
            {t(add.isPending ? 'Adding source…' : 'Add source')}
          </Button>
        </>
      }
    >
      {held && (
        <p className="warning">
          {t('Configuration changes are paused until the gateway state is verified.')}
        </p>
      )}
      <form id={id} onSubmit={submit} className="stack" noValidate autoComplete="off">
        <Field
          data-autofocus
          label={t('Repository address')}
          required
          autoCapitalize="none"
          spellCheck={false}
          value={address}
          disabled={disabled}
          onChange={(event) => {
            setAddress(event.target.value);
            add.reset();
          }}
          error={
            submitted && invalid
              ? t('Use a repository URL without credentials, query or fragment.')
              : undefined
          }
          hint={t('HTTPS, SSH or an absolute file:/// URL. Never include a password or token.')}
        />
        <div>
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              setAddress(official);
              add.reset();
            }}
            disabled={disabled}
          >
            {t('Use official repository')}
          </Button>
        </div>
        <Field
          label={t('Branch, tag or full commit')}
          autoCapitalize="none"
          spellCheck={false}
          value={ref}
          onChange={(event) => {
            setRef(event.target.value);
            add.reset();
          }}
          disabled={disabled}
          hint={t('Leave blank to follow the default branch.')}
        />
        <p>{t('Only Sync reads Git. Adding this address will not load any scripts.')}</p>
        <Failure error={add.error} write />
      </form>
    </Modal>
  );
}

export function SyncButton({ source, disabled }: { source: StrategySource; disabled: boolean }) {
  const { t } = useLocale();
  const scope = useReviewScope();
  const sync = useSyncSource();
  const held = useContextHold();
  const toast = useToast();
  const text = t(sync.isPending ? 'Syncing…' : 'Sync');
  return (
    <div className="stack-sm">
      <Button
        variant="outline"
        aria-busy={sync.isPending}
        disabled={disabled || sync.isPending || !!held}
        aria-label={t('Sync {name}', { name: source.name || source.repositoryUrl })}
        onClick={() =>
          sync.mutate(
            { source, beforeSend: scope.capture().beforeSend },
            {
              onSuccess: (result) =>
                toast.show({
                  variant: 'success',
                  title: 'Snapshot updated',
                  description: result.name + ' · ' + shortHash(result.commit!),
                }),
            },
          )
        }
      >
        <RefreshCw aria-hidden className={sync.isPending ? 'requesting' : undefined} />
        {text}
      </Button>
      {sync.isPending && (
        <span className="sr-only" role="status">
          {text}
        </span>
      )}
      {sync.error && sync.variables?.source.syncRevision === source.syncRevision && (
        <Failure error={sync.error} title={t('Sync failed')} write />
      )}
    </div>
  );
}

export function RemoveSource({ source, close }: { source: StrategySource; close: () => void }) {
  const { t } = useLocale();
  const toast = useToast();
  const mutation = useRemoveSource();
  const review = useControlReview(async () => {
    const { sources } = await listSources();
    return sources.find((row) => row.id === source.id);
  });
  const current = review.data?.input;
  const ready = current && sameSource(current, source);
  return (
    <ConfirmDialog
      configWrite
      title={t('Remove this Git source?')}
      action={t('Remove source')}
      summary={source.name || source.repositoryUrl}
      expireOnConflict
      onClose={close}
      blocked={
        ready
          ? undefined
          : review.data
            ? t('The source changed. Reload the snapshot and review it again.')
            : t('Preparing review…')
      }
      onConfirm={async (beforeSend) => {
        if (!review.data || !ready)
          throw new Error('The source changed. Reload the snapshot and review it again.');
        return mutation.mutateAsync({ source, revision: review.data.revision, beforeSend });
      }}
      onSuccess={() => {
        toast.show({ title: 'Source removed' });
        close();
      }}
    >
      <QueryNotice query={review} label={t('Source')} />
      <SourceFacts source={source} />
      <p>
        {t(
          'Remove the subscription and its snapshot only. Registered scripts, name ownership, aliases and instances will not change.',
        )}
      </p>
    </ConfirmDialog>
  );
}
