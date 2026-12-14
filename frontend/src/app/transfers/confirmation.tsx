'use client';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import { UnsentOperation } from '@/lib/api/errors';
import { useContextHold } from '@/components/context-status';
import { useRef, useState } from 'react';
import { useLocale } from '@/components/providers/locale-provider';
import { useSubmitTransfer } from '@/lib/hooks/use-transfers';
import type { TransferReview } from '@/lib/types';
import { Modal } from '@/components/modal';
import { Button } from '@/components/ui/button';
import { CheckField } from '@/components/fields';
import { Notice, Timestamp } from '@/components/feedback';
import { useClock } from '@/lib/hooks/use-clock';
import { Terms } from './details';

export function Confirmation({
  value,
  blocked,
  close,
  complete,
}: {
  value: TransferReview;
  blocked: boolean;
  close: () => void;
  complete: (id: string) => void;
}) {
  const { t } = useLocale();
  const hold = useContextHold();
  const scope = useReviewScope();
  const [frozen, setFrozen] = useState(false);
  if (hold && !frozen) setFrozen(true);
  const submit = useSubmitTransfer();
  const suspended = frozen || scope.left || submit.error instanceof UnsentOperation;
  const sent = useRef(false);
  const [approved, approve] = useState(false);
  const now = useClock(1000);
  const expired = now >= value.expires;
  const busy = submit.isPending;
  function send() {
    if (sent.current || !approved || blocked || suspended || Date.now() >= value.expires) return;
    sent.current = true;
    const { active, beforeSend } = scope.capture();
    submit.mutate(
      { review: value, confirm: true, beforeSend },
      {
        onSettled: (_receipt, error) => {
          if (active() && !(error instanceof UnsentOperation)) complete(value.id);
        },
      },
    );
  }
  return (
    <Modal
      title={t('Review internal transfer')}
      size="default"
      onClose={close}
      busy={busy}
      footer={
        <>
          <Button variant="outline" data-autofocus disabled={busy} onClick={close}>
            {t('Cancel')}
          </Button>
          <Button
            variant="destructive"
            disabled={!approved || busy || expired || blocked || suspended}
            onClick={send}
          >
            {t(busy ? 'Submitting…' : 'Confirm transfer')}
          </Button>
        </>
      }
    >
      <div className="stack">
        <Notice tone="warning" title={t('Moves actual account funds')}>
          <p>
            {t(
              'This is not a simulation. The transfer can reduce available trading collateral. Strategies and existing orders will not be stopped.',
            )}
          </p>
        </Notice>
        <Terms row={value} />
        <div className="stack-sm">
          <p>
            {t('Review expires')}: <Timestamp value={value.expires} />
          </p>
          <p className="hint">
            {t(
              'No funds are reserved yet. The gateway rechecks the account, balance and local dependencies before sending.',
            )}
          </p>
          {busy ? (
            <p role="status">{t('Waiting for the gateway. Do not send another transfer.')}</p>
          ) : suspended ? (
            <Notice tone="danger" announce>
              {t(
                hold
                  ? 'Configuration changes and transfers are paused. Close this review and check the gateway status.'
                  : 'This review is no longer valid. Close it and review the transfer again.',
              )}
            </Notice>
          ) : expired || blocked ? (
            <Notice tone="danger" announce>
              {t(
                'Review expired or account changed. Close this review and inspect the account again.',
              )}
            </Notice>
          ) : (
            <CheckField
              checked={approved}
              onChange={(e) => approve(e.target.checked)}
              label={t(
                'I verified the account, direction, asset and amount and understand this moves funds.',
              )}
            />
          )}
        </div>
      </div>
    </Modal>
  );
}
