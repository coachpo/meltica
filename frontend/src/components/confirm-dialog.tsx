'use client';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import { useContextHold } from '@/components/context-status';
import { useAccess } from './access';
import { useLocale } from '@/components/providers/locale-provider';

import { useState, useRef, useLayoutEffect, type ReactElement, type ReactNode } from 'react';
import {
  ApiError,
  isUnverifiedContext,
  MissingOperationReceipt,
  PartialOperationReceipt,
  MissingTaskReceipt,
  MissingRestoreReceipt,
} from '@/lib/api/errors';
import { LaunchRecovery } from './market/launch-recovery';
import { Modal } from './modal';
import { Failure } from './feedback';
import { Button } from './ui/button';

interface ConfirmProps<Result> {
  size?: 'compact' | 'default' | 'wide';
  title: string;
  action: string;
  summary: ReactNode;
  children?: ReactNode;
  blocked?: string | ReactElement;
  configWrite?: boolean;
  destructive?: boolean;
  expireOnConflict?: boolean;
  expireOnFailure?: boolean;
  renderFailure?: (error: unknown) => ReactNode;
  onClose: () => void;
  onConfirm: (beforeSend: () => void) => Promise<Result>;
  // Route changes, draft deletion and follow-up dialogs belong to the still-mounted review.
  onSuccess?: (result: Result) => void;
  // Retain a verified result without navigating from a different screen.
  onLateSuccess?: (result: Result) => void;
}

export function ConfirmDialog<Result>({
  size = 'compact',
  title,
  action,
  summary,
  children,
  blocked: reason,
  configWrite = false,
  destructive = true,
  expireOnConflict = false,
  expireOnFailure = false,
  renderFailure,
  onClose,
  onConfirm,
  onSuccess,
  onLateSuccess,
}: ConfirmProps<Result>) {
  const { t } = useLocale();

  const hold = useContextHold();
  const blocked =
    configWrite && hold
      ? t('Configuration changes are paused until the gateway state is verified.')
      : reason;
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>();
  const scope = useReviewScope();
  const receipt = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (!failure) return;
    const target = receipt.current;
    target?.focus({ preventScroll: true });
    target?.scrollIntoView({ block: 'nearest' });
  }, [failure]);
  const access = useAccess();
  const [opened] = useState(access.revision);
  const changed = opened !== access.revision;
  const expired =
    scope.left ||
    changed ||
    (expireOnFailure && !!failure) ||
    (failure instanceof ApiError &&
      (failure.status === 412 || (expireOnConflict && failure.status === 409))) ||
    failure instanceof PartialOperationReceipt ||
    failure instanceof MissingOperationReceipt ||
    isUnverifiedContext(failure) ||
    failure instanceof MissingRestoreReceipt;
  async function submit() {
    if (busy || blocked || expired) return;
    const { active, beforeSend } = scope.capture();
    setBusy(true);
    setFailure(undefined);
    let result: Result;
    try {
      result = await onConfirm(beforeSend);
    } catch (error) {
      setFailure(error);
      return;
    } finally {
      setBusy(false);
    }
    if (!active()) return onLateSuccess?.(result);
    if (onSuccess) onSuccess(result);
    else onClose();
  }
  return (
    <Modal
      title={title}
      description={summary}
      size={size}
      busy={busy}
      onClose={onClose}
      footer={
        <>
          <Button data-autofocus variant="outline" disabled={busy} onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button
            variant={destructive ? 'destructive' : 'default'}
            disabled={!!blocked || busy || expired}
            onClick={submit}
          >
            {busy ? t('Submitting…') : action}
          </Button>
        </>
      }
    >
      <fieldset className="stack min-w-0" disabled={busy}>
        {children}
        {blocked &&
          !isUnverifiedContext(failure) &&
          (typeof blocked === 'string' ? (
            <p className="warning">{blocked}</p>
          ) : (
            !expired && blocked
          ))}
      </fieldset>
      {busy && <p role="status">{t('Waiting for the gateway…')}</p>}
      {scope.left && !changed && !failure && (
        <p role="alert" className="warning">
          {t('This review has closed. Review the action again.')}
        </p>
      )}
      {(!!failure || changed) && (
        <div ref={receipt} tabIndex={-1}>
          {failure instanceof MissingTaskReceipt ? (
            <LaunchRecovery launch={failure.launch} close={onClose} />
          ) : changed &&
            !(failure instanceof PartialOperationReceipt) &&
            !(failure instanceof MissingOperationReceipt) &&
            !(failure instanceof MissingRestoreReceipt) &&
            !isUnverifiedContext(failure) ? (
            <p role="alert" className="warning">
              {t('Access changed. Review the action again.')}
            </p>
          ) : (
            (renderFailure?.(failure) ?? <Failure error={failure} write />)
          )}
        </div>
      )}
    </Modal>
  );
}
