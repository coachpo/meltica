'use client';
import { resourceLabel } from '@/lib/display';
import { wallet } from '@/lib/wallet';
import { useAccess } from '@/components/access';
import { useLocale } from '@/components/providers/locale-provider';
import { useTransferImpact } from '@/lib/hooks/use-transfer-impact';
import { CopyButton, Failure, Notice } from '@/components/feedback';
import { Status } from '@/components/states';
import { Pagination } from '@/components/pagination';
import { Button } from '@/components/ui/button';
import { useState } from 'react';
import type { TransferImpact } from '@/lib/types';

export function useProviderImpact(names: string[]) {
  const { t } = useLocale();
  const access = useAccess();
  const check = useTransferImpact(names, access);
  const blocked = !check.active ? undefined : check.waiting ? (
    <p role="status">{t('Reading the local transfer journal…')}</p>
  ) : check.needsAccess ? (
    <Notice tone="warning" announce>
      <p>
        {t(
          'Enter your gateway token to view private transfer history. Do not enter exchange credentials here.',
        )}
      </p>
      <div>
        <Button type="button" variant="outline" onClick={access.open}>
          {t('Open Access')}
        </Button>
      </div>
    </Notice>
  ) : check.error ? (
    <Failure error={check.error} retry={check.recheck} />
  ) : undefined;
  return { ...check, blocked };
}

function OpenDebits({ rows }: { rows: TransferImpact['transfers'] }) {
  const ui = useLocale();
  const { t } = ui;
  const [{ offset, limit }, page] = useState({ offset: 0, limit: 10 });
  const first = Math.min(offset, Math.max(0, Math.ceil(rows.length / limit) - 1) * limit);
  return (
    <div className="stack-sm">
      <div className="cluster warning" role="status">
        <strong>{t(rows.length === 1 ? 'Unresolved transfer' : 'Unresolved transfers')}</strong>
        <span className="mono">{ui.amount(rows.length)}</span>
      </div>
      <Pagination
        label={t('Unresolved transfers')}
        result={{ total: rows.length }}
        offset={first}
        limit={limit}
        onChange={(offset, limit) => page({ offset, limit })}
      >
        <ul className="divide sheet">
          {rows.slice(first, first + limit).map((row) => (
            <li className="stack-sm px-4 py-3" key={row.id}>
              <div className="between">
                <strong className="mono">
                  {ui.amount(row.amount)} {row.asset}
                </strong>
                <Status tone={row.state === 'pending' ? 'info' : 'warn'}>
                  {t(row.state === 'pending' ? 'Pending' : 'Unconfirmed')}
                </Status>
              </div>
              <span>
                {wallet(row.from, ui)} → {wallet(row.to, ui)}
              </span>
              <span className="hint">
                {resourceLabel(row.provider)} · {row.venue} · {row.account}
              </span>
              <CopyButton display="code" value={row.id} label={t('Copy request ID')} />
            </li>
          ))}
        </ul>
      </Pagination>
    </div>
  );
}

export function ProviderImpact({
  check,
  removing,
  replacing,
}: {
  check: ReturnType<typeof useProviderImpact>;
  removing?: boolean;
  replacing?: boolean;
}) {
  const { t } = useLocale();
  if (!removing && !replacing) return null;
  return (
    <div className="stack-sm">
      {removing && (
        <p className="warning">
          {t(
            'Removing a provider also deletes its balance history. Order history may block removal.',
          )}
        </p>
      )}
      {replacing && (
        <p>{t('Changing accounts keeps balance history under the same connection name.')}</p>
      )}
      <p className="hint">
        {t(
          'The journal and any holds remain. Exchange checks need the original connection name and account.',
        )}
      </p>
      {check.active && !check.blocked && !check.disabled && !check.rows.length && (
        <p role="status">{t('No unresolved transfers for these connections.')}</p>
      )}
      {check.disabled && !check.blocked && (
        <p role="status">
          {t('This gateway does not provide authenticated access to transfers or their history.')}
        </p>
      )}
      {check.rows.length > 0 && <OpenDebits rows={check.rows} />}
    </div>
  );
}
