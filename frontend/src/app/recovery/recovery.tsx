'use client';
import { useAccess } from '@/components/access';
import { useContextHold } from '@/components/context-status';
import { isUnverifiedContext, MissingRestoreReceipt } from '@/lib/api/errors';
import { readReview, type Reviewed } from '@/lib/api/control';
import { useLocale } from '@/components/providers/locale-provider';

import { useId, useLayoutEffect, useRef, useState, type ChangeEvent } from 'react';
import { Code, Copy, Download, FileInput, RotateCcw } from 'lucide-react';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useContextBackupQuery, useRestoreContextBackupMutation } from '@/lib/hooks/use-context';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import { fetchContextBackup } from '@/lib/api/context';
import { fetchProviders } from '@/lib/api/providers';
import { fetchInstances } from '@/lib/api/instances';
import { formatContextBackupPayload } from '@/lib/context-backup';
import { readUtf8 } from '@/lib/utf8';
import { documentProblem } from '@/lib/document';
import { bytes, downloadJSON, errorText, requestLimit, resourceLabel } from '@/lib/display';
import type { ContextBackupPayload } from '@/lib/types';
import { CodeViewer, CodeEditor } from '@/components/code';
import { Button } from '@/components/ui/button';
import { FileField } from '@/components/fields';
import { useToast } from '@/components/ui/toast-provider';
import { Empty, Failure, Heading, Notice, QueryNotice, Refresh } from '@/components/feedback';
import { Facts } from '@/components/records';
import { Modal } from '@/components/modal';
import { ProviderImpact, useProviderImpact } from '@/components/provider-impact';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { LimitChanges } from '@/components/limit-changes';
import { reviewContext, parseBackup, previewImpact, type Current } from './comparison';

const snapshotActions = [
  { kind: 'download', label: 'Download JSON', icon: Download },
  { kind: 'copy', label: 'Copy snapshot', icon: Copy },
  { kind: 'view', label: 'View JSON', icon: Code },
] as const;
type SnapshotAction = (typeof snapshotActions)[number]['kind'];

export function Recovery() {
  const { t, amount } = useLocale();

  const access = useAccess();
  const awaitingVerification = !!useContextHold();
  const query = useContextBackupQuery(!awaitingVerification);
  const uncertain = awaitingVerification || isUnverifiedContext(query.error);

  const restore = useRestoreContextBackupMutation();
  const screen = useReviewScope();
  const { show } = useToast();
  const [exporting, setExport] = useState<SnapshotAction>();
  const [snapshot, setSnapshot] = useState<string>();
  const [error, setError] = useState<unknown>();
  const [review, setReview] = useState<
    { target: ContextBackupPayload; access: number } & Reviewed<Current>
  >();
  const [restored, setRestored] = useState(false);
  const [key, reset] = useState(0);
  // A GET or POST already in flight may arrive after recovery, even
  // after the warning has cleared. Do not export it or clear the draft.
  const generation = useRef(0);
  useLayoutEffect(
    () => () => {
      generation.current++;
    },
    [uncertain],
  );
  const [lastUncertain, setLastUncertain] = useState(uncertain);
  if (lastUncertain !== uncertain) {
    // Retire old export/receipt state on either edge. The import editor
    // keeps its own draft and never remounts on a gateway transition.
    setLastUncertain(uncertain);
    setRestored(false);
    setSnapshot(undefined);
    setExport(undefined);
    setError(undefined);
    if (!uncertain) setReview(undefined);
  }

  async function loadCurrent(): Promise<Current> {
    const [snapshot, providers, instances] = await Promise.all([
      fetchContextBackup(),
      fetchProviders(),
      fetchInstances(),
    ]);
    return { snapshot, providers, instances };
  }
  async function exportSnapshot(kind: SnapshotAction) {
    if (uncertain || exporting) return;
    const ticket = generation.current;
    const { active } = screen.capture();
    const canExport = () => active() && ticket === generation.current;
    setError(undefined);
    setExport(kind);
    try {
      const current = await fetchContextBackup();
      if (!canExport()) return;
      const text = formatContextBackupPayload(current);
      if (kind === 'view') {
        setSnapshot(text);
        return;
      }
      if (kind === 'copy') {
        if (!navigator.clipboard)
          throw new Error('Clipboard API unavailable. Download the JSON file instead.');
        await navigator.clipboard.writeText(text);
        if (!canExport()) return;
        show({ title: 'Snapshot copied', variant: 'success' });
      } else {
        downloadJSON(current, 'meltica-context');
        show({ title: 'Snapshot download requested', variant: 'success' });
      }
    } catch (reason) {
      if (!canExport()) return;
      setError(reason);
      const message = errorText(reason);
      show({
        title: 'Export failed',
        description: ({ problem }) => problem(message),
        variant: 'destructive',
      });
    } finally {
      if (ticket === generation.current) setExport(undefined);
    }
  }
  const current = !uncertain && query.data;
  return (
    <div className="page-main">
      <Heading title={t('Backup & restore')}>
        <Refresh queries={[query]} label={t('Refresh snapshot')} />
      </Heading>
      {restore.error instanceof MissingRestoreReceipt && !uncertain && !review && (
        <Failure error={restore.error} />
      )}
      {restored && !uncertain && (
        <Notice tone="success" title={t('Context restored')} announce>
          <p>
            {t(
              'Dynamic providers and instances were stopped at restore time. Check their current state, credentials and order mode before starting them.',
            )}
          </p>
          <div className="cluster">
            <Link href="/connections">{t('Review connections')}</Link>
            <Link href="/instances">{t('Review instances')}</Link>
          </div>
        </Notice>
      )}
      <div className="form-grid items-start">
        <section className="sheet inset stack">
          <h2>{t('Save the current context')}</h2>
          <p>
            {t('Export dynamic providers, strategy instances and the current risk limits as JSON.')}
          </p>
          {!awaitingVerification && <QueryNotice query={query} label={t('Current context')} />}
          {current && (
            <>
              <Facts
                rows={[
                  [t('Dynamic providers'), amount(current.providers.length)],
                  [t('Dynamic instances'), amount(current.lambdas.length)],
                  [t('Risk limits'), t('Included')],
                  [
                    t('Request size'),
                    t('{count} bytes', { count: bytes(JSON.stringify(current)) }),
                  ],
                ]}
              />
              {bytes(JSON.stringify(current)) > requestLimit && (
                <Notice tone="warning">
                  {t(
                    'This snapshot exceeds 1 MiB and cannot be restored in one request. Keep the export for review.',
                  )}
                </Notice>
              )}
            </>
          )}
          <div className="cluster">
            {snapshotActions.map(({ kind, label, icon: Icon }) => {
              // Keep the initiating button focused for a retry or the preview's focus return.
              const busy = exporting === kind;
              return (
                <Button
                  key={kind}
                  variant={kind === 'download' ? 'default' : 'outline'}
                  disabled={uncertain || (exporting !== undefined && !busy)}
                  aria-disabled={busy || undefined}
                  aria-busy={busy}
                  onClick={() => exportSnapshot(kind)}
                >
                  <Icon aria-hidden />
                  {t(label)}
                </Button>
              );
            })}
          </div>
          {exporting && <p role="status">{t('Reading a fresh snapshot…')}</p>}
          <Failure error={error} title={t('Export failed')} />
          <p className="hint">
            {t(
              'Excludes credentials, gateway-managed resources, module source, orders, executions and balances.',
            )}
          </p>
        </section>
        <ImportForm
          key={key}
          uncertain={uncertain}
          validate={async (target) => {
            const ticket = generation.current;
            const pending = await readReview(loadCurrent);
            if (ticket !== generation.current) return;
            setRestored(false);
            setReview({ target, access: access.revision, ...pending });
          }}
        />
      </div>
      {snapshot && !uncertain && (
        <Modal title={t('Context snapshot')} size="wide" onClose={() => setSnapshot(undefined)}>
          <CodeViewer language="json" label={t('Exported JSON')} value={snapshot} height="55dvh" />
        </Modal>
      )}
      {review && (
        <Review
          target={review.target}
          current={review.input}
          changed={access.revision !== review.access}
          close={() => setReview(undefined)}
          refresh={async () => {
            const ticket = generation.current;
            const fresh = await readReview(loadCurrent);
            if (ticket === generation.current)
              setReview({ target: review.target, access: access.revision, ...fresh });
          }}
          restore={async (beforeSend, transferReview) => {
            const ticket = generation.current;
            const latest = await loadCurrent();
            beforeSend();
            if (ticket !== generation.current) return false;
            if (reviewContext(latest) !== reviewContext(review.input)) {
              throw new Error(
                'The context changed. Cancel and refresh the comparison before you restore.',
              );
            }
            await restore.mutateAsync({
              input: review.target,
              revision: review.revision,
              transferReview,
              beforeSend,
            });
            return ticket === generation.current;
          }}
          restored={() => {
            reset(key + 1);
            setReview(undefined);
            setRestored(true);
          }}
        />
      )}
    </div>
  );
}

function ImportForm({
  validate,
  uncertain,
}: {
  uncertain: boolean;
  validate: (payload: ContextBackupPayload) => Promise<void>;
}) {
  const ui = useLocale();
  const { t, label } = ui;

  const id = useId();
  const { show } = useToast();
  const [name, setName] = useState('');
  const [text, setText] = useState('');
  const [reading, read] = useState('');
  const [replacedFailed, failReplacement] = useState(false);
  const [message, setMessage] = useState('');
  const [busy, setBusy] = useState(false);
  const [invalid, setInvalid] = useState<ReturnType<typeof documentProblem>>();
  const [failure, setFailure] = useState<unknown>();
  const [version, setVersion] = useState(0);
  const revision = useRef(0);

  function edit(value: string) {
    revision.current++;
    failReplacement(false);
    setText(value);
    setName('');
    setInvalid(undefined);
    setMessage('');
    setFailure(undefined);
  }
  async function upload(event: ChangeEvent<HTMLInputElement>) {
    const file = event.target.files?.[0];
    event.target.value = '';
    if (!file) return;
    const ticket = ++revision.current;
    read(file.name);
    failReplacement(false);
    setMessage('');
    setInvalid(undefined);
    setFailure(undefined);
    try {
      if (!file.name.toLowerCase().endsWith('.json')) throw new Error('Choose a JSON file.');
      const input = await readUtf8(file, 'json');
      if (ticket !== revision.current) return;
      const clean = parseBackup(input);
      edit(formatContextBackupPayload(clean));
      setName(file.name);
      setVersion(version + 1);
      setMessage('File loaded. Sensitive settings have been removed.');
      show({ title: 'Backup file loaded', variant: 'success' });
    } catch (reason) {
      if (ticket !== revision.current) return;
      const m = documentProblem(reason);
      failReplacement(true);
      setInvalid(() => m);
      setMessage('');
      show({ title: 'Import failed', description: m, variant: 'destructive' });
    } finally {
      read('');
    }
  }

  async function check() {
    if (busy || reading || replacedFailed) return;
    revision.current++;
    setInvalid(undefined);
    setFailure(undefined);
    let parsed: ContextBackupPayload;
    try {
      parsed = parseBackup(text);
      setText(formatContextBackupPayload(parsed));
      // Drop undo history so redacted values cannot be restored into the editor.
      setVersion(version + 1);
      setMessage('Document structure verified. Sensitive settings have been removed.');
    } catch (reason) {
      const m = documentProblem(reason);
      setInvalid(() => m);
      setMessage('');
      show({
        title: 'Validation failed',
        description: m,
        variant: 'destructive',
      });
      return;
    }
    setBusy(true);
    try {
      await validate(parsed);
    } catch (error) {
      if (!isUnverifiedContext(error)) setFailure(error);
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className="sheet inset stack">
      <h2>{t('Restore a backup')}</h2>
      <p>
        {t(
          'Review a complete replacement before applying it. The sanitized request must fit within 1 MiB.',
        )}
      </p>
      <div className="field">
        <FileField
          label={t('Import JSON file')}
          id={id}
          accept=".json,application/json"
          onChange={upload}
          disabled={busy || !!reading}
        />
        {reading && <p role="status">{t('Reading {file}…', { file: reading })}</p>}
        {replacedFailed && text && (
          <Notice tone="warning" announce>
            {t(
              'The replacement file was not loaded. Edit the existing document or choose another file to continue.',
            )}
          </Notice>
        )}
        {!reading && !replacedFailed && name && (
          <p className="hint">{t('Loaded {file}', { file: name })}</p>
        )}
      </div>
      <CodeEditor
        key={version}
        label={t('Backup JSON')}
        language="json"
        value={text}
        height="14rem"
        error={invalid?.(ui)}
        readOnly={busy || !!reading}
        onChange={edit}
      />
      <div className="between">
        <span className="hint">{t('{count} characters', { count: text.length })}</span>
        <Button
          variant="link"
          disabled={!text || busy || !!reading}
          onClick={() => {
            edit('');
            setVersion(version + 1);
          }}
        >
          {t('Clear document')}
        </Button>
      </div>
      {message && (
        <p className="hint" role="status">
          {label(message)}
        </p>
      )}
      <Failure title={t('Cannot compare with the current context')} error={failure} />
      <div>
        <Button
          variant="outline"
          onClick={check}
          disabled={uncertain || busy || !!reading || replacedFailed}
        >
          <FileInput aria-hidden />
          {busy ? t('Checking context…') : t('Validate backup')}
        </Button>
      </div>
    </section>
  );
}

function Review({
  changed,
  target,
  current,
  close,
  refresh,
  restore,
  restored,
}: {
  changed: boolean;
  target: ContextBackupPayload;
  current: Current;
  close: () => void;
  refresh: () => Promise<void>;
  restore: (beforeSend: () => void, transferReview?: string) => Promise<boolean>;
  restored: () => void;
}) {
  const { t, amount } = useLocale();

  const uncertain = useContextHold();
  const single = uncertain?.contextState === 'change_unverified';
  const [confirm, setConfirm] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [failure, setFailure] = useState<unknown>();
  const impact = previewImpact(current, target);
  const accounts = useProviderImpact([...impact.removeProviders, ...impact.changedAdapters]);
  const accountWarning = (
    <ProviderImpact
      removing={impact.removeProviders.length > 0}
      replacing={impact.changedAdapters.length > 0}
      check={accounts}
    />
  );
  const names = (list: string[]) => list.map(resourceLabel).join(', ') || t('None');
  const limits = <LimitChanges base={current.snapshot.risk} next={target.risk} />;
  const nextStart = impact.live.length > 0 && (
    <Notice title={t('Live order mode on next start')} tone="warning">
      {names(impact.live)}
    </Notice>
  );
  const affected: [string, string[]][] = [
    [t('Providers to stop'), impact.active.providers],
    [t('Instances to stop'), impact.active.instances],
    [t('Remove providers'), impact.removeProviders],
    [t('Remove instances'), impact.removeInstances],
    [t('Change adapters'), impact.changedAdapters],
  ];
  const listed: [string, string[]][] = [
    ...affected,
    [t('Instances with open orders'), impact.unsettled],
  ];
  const consequences = listed
    .filter(([, values]) => values.length > 0)
    .map(([label, values]): [string, string] => [
      label + ' (' + amount(values.length) + ')',
      names(values),
    ]);
  return (
    <>
      <Modal
        title={t('Review context replacement')}
        description={t(
          'The gateway will replace all dynamic resources and apply the imported risk limits. This is not a merge.',
        )}
        size="wide"
        onClose={close}
        busy={refreshing}
        footer={
          <>
            <Button variant="outline" onClick={close} disabled={refreshing}>
              {t('Cancel')}
            </Button>
            <Button
              variant="outline"
              disabled={refreshing || !!uncertain}
              onClick={async () => {
                setRefreshing(true);
                setFailure(undefined);
                try {
                  await refresh();
                  accounts.refresh();
                } catch (e) {
                  setFailure(e);
                } finally {
                  setRefreshing(false);
                }
              }}
            >
              {t('Refresh comparison')}
            </Button>
            <Button
              variant="destructive"
              disabled={
                !!uncertain ||
                changed ||
                !!impact.starting.length ||
                !!impact.pending.length ||
                !!impact.missing.length ||
                refreshing ||
                !!failure ||
                !!accounts.blocked
              }
              onClick={() => {
                accounts.recheck();
                setConfirm(true);
              }}
            >
              {t('Review restore')}
            </Button>
          </>
        }
      >
        {uncertain ? (
          <Notice
            tone="danger"
            title={t(single ? 'Configuration write unverified' : 'Restore outcome unverified')}
          >
            {t(
              single
                ? 'Check the database before restarting the gateway. Do not repeat this change.'
                : 'Do not retry the restore. Verify the database before restarting the gateway.',
            )}
          </Notice>
        ) : (
          <Failure error={failure} />
        )}
        {changed && (
          <Notice tone="warning" announce>
            {t('Access changed. Review the action again.')}
          </Notice>
        )}
        {impact.starting.length > 0 && (
          <Notice
            tone="warning"
            title={t('Wait for these connections to finish starting, then refresh the comparison.')}
          >
            {names(impact.starting)}
          </Notice>
        )}
        {impact.unsettled.length > 0 && (
          <Notice tone="warning" title={t('Instances with open orders')}>
            {names(impact.unsettled)}
            <p>
              {t(
                'Open orders keep their owner and exposure. Deletion or a change of strategy, resolved hash or trading scope isolates late fills. After a settings-only edit, the same instance can still receive them when running.',
              )}
            </p>
          </Notice>
        )}
        {impact.pending.length > 0 && (
          <Notice tone="warning" title={t('Retry incomplete stops before replacing the context.')}>
            {names(impact.pending)}
          </Notice>
        )}
        {impact.missing.length > 0 && (
          <Notice title={t('Missing providers')} tone="danger">
            {names(impact.missing)}
          </Notice>
        )}
        <Facts
          rows={[
            ...affected.map(([label, values]): [string, string] => [label, names(values)]),
            [t('Connections with stored credentials'), names(impact.credentials)],
            [t('Install stopped providers'), names(target.providers.map((item) => item.name))],
            [t('Install stopped instances'), names(target.lambdas.map((item) => item.id))],
          ]}
        />
        {accounts.blocked}
        {accountWarning}
        {nextStart}
        {!target.lambdas.length && !target.providers.length && (
          <Empty title={t('Empty replacement')}>
            <p>{t('All dynamic providers and instances will be removed.')}</p>
          </Empty>
        )}
        <Notice>
          {t(
            'Existing credentials carry over only for the same provider name and adapter. The gateway checks adapters, revision pins and database dependencies when you submit.',
          )}
        </Notice>
        <h2>{t('Risk changes')}</h2>
        {limits}
        <details>
          <summary>{t('Review sanitized definitions')}</summary>
          <CodeViewer
            language="json"
            label={t('Proposed context')}
            value={formatContextBackupPayload(target)}
          />
        </details>
      </Modal>
      {confirm && (
        <ConfirmDialog
          title={t('Replace gateway context')}
          size="default"
          expireOnFailure
          renderFailure={(error) => <Failure error={error} />}
          action={t('Replace context')}
          blocked={
            uncertain
              ? t(single ? 'Configuration write unverified' : 'Restore outcome unverified')
              : accounts.blocked
          }
          summary={t(
            'This replaces every dynamic definition. The imported limits also apply to gateway-managed instances.',
          )}
          onClose={() => setConfirm(false)}
          onSuccess={(applied) => {
            if (applied) restored();
            else setConfirm(false);
          }}
          onConfirm={async (beforeSend) => {
            try {
              const transferReview = await accounts.verify();
              beforeSend();
              return await restore(beforeSend, transferReview);
            } catch (error) {
              setFailure(error);
              throw error;
            }
          }}
        >
          <div className="cluster warning">
            <RotateCcw aria-hidden />
            {t('Restored resources stay stopped.')}
          </div>
          {limits}
          {consequences.length > 0 && <Facts rows={consequences} />}
          {nextStart}
          {accountWarning}
          <p>
            {t(
              'Open orders are not canceled. Save the current context first if you need to restore it later.',
            )}
          </p>
        </ConfirmDialog>
      )}
    </>
  );
}
