'use client';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import { resourceLabel } from '@/lib/display';
import { useRef, useState } from 'react';
import { useLocale } from '@/components/providers/locale-provider';
import {
  useTransferIndex,
  useTransferRecord,
  useCheckTransfer,
  useTransferInbox,
} from '@/lib/hooks/use-transfers';
import type { TransferRecord } from '@/lib/types';
import { Button } from '@/components/ui/button';
import type { TransferFilter } from '@/lib/api/transfers';
import { Field, SelectField, focusInvalid } from '@/components/fields';
import { Facts, Records } from '@/components/records';
import { Pagination } from '@/components/pagination';
import {
  Notice,
  QueryNotice,
  Failure,
  Empty,
  Refresh,
  Timestamp,
  CopyButton,
} from '@/components/feedback';
import { Modal } from '@/components/modal';
import { State, Terms, RequestID } from './details';
import { wallet } from '@/lib/wallet';
import {
  mergeTransfer,
  outstanding,
  matchesTransferState,
  type TransferAttempt,
} from '@/lib/transfer-evidence';
import { venueName } from '@/lib/markets';

function Outcome({
  row,
  enabled,
  unsaved,
}: {
  row: TransferRecord;
  enabled: boolean;
  unsaved?: string;
}) {
  const ui = useLocale();
  const { t, label } = ui;
  const scope = useReviewScope();
  const check = useCheckTransfer();
  const unresolved = outstanding(row);
  const localOnly = row.code === 'awaiting_dispatch';
  const unmatched = !localOnly && row.venue === 'binance' && (!row.venueId || !!unsaved);
  return (
    <>
      <div className="between">
        <State value={row.state} />
        {unresolved && enabled && !unmatched && (
          <Button
            variant="outline"
            onClick={() => check.mutate({ prior: row, beforeSend: scope.capture().beforeSend })}
            disabled={check.isPending}
          >
            {t(
              check.isPending
                ? 'Checking…'
                : localOnly
                  ? 'Check local dispatch'
                  : 'Check at exchange',
            )}
          </Button>
        )}
      </div>
      {unresolved && (
        <>
          <Notice tone="warning">
            <p>
              {t(
                'Do not send again. An acknowledgment is not settlement. New debits from the same wallet and asset are blocked while the outcome is unresolved.',
              )}
            </p>
            {unmatched && unsaved ? (
              <p>
                {t(
                  'The exchange returned an ID but the journal did not save it. The gateway cannot verify it from this record.',
                )}
              </p>
            ) : unmatched ? (
              <p>
                {t(
                  'The local journal has no usable Binance transfer ID. Do not match by amount or time. Verify the original request in the exchange account.',
                )}
              </p>
            ) : enabled && localOnly ? (
              <p>
                {t(
                  'A local check can release this debit only after verifying that it was never sent.',
                )}
              </p>
            ) : enabled ? (
              <p>{t('Checking performs a signed lookup only. It never resends the transfer.')}</p>
            ) : (
              <p>{t('Exchange checks are disabled on this gateway.')}</p>
            )}
          </Notice>
        </>
      )}
      {row.state === 'succeeded' && (
        <Notice tone="success">
          {t('Exchange history confirms this transfer. Balance snapshots may update later.')}
        </Notice>
      )}
      {row.state === 'failed' && (
        <Notice tone="danger">
          {t(
            row.code === 'not_sent'
              ? 'Local authorization changed before dispatch. Not sent.'
              : 'The transfer failed. Check the original account before making a new request.',
          )}
        </Notice>
      )}
      {unresolved && <Failure error={check.error} title={t('Transfer not confirmed')} />}
      <Facts
        rows={[
          [t('Requested'), <Timestamp key="req" value={row.requested} />],
          [t('Last journal update'), <Timestamp key="upd" value={row.updated} />],
          [
            t('Exchange transfer ID'),
            row.venueId && (
              <CopyButton
                key="id"
                display="code"
                value={row.venueId}
                label={t('Copy exchange ID')}
              />
            ),
          ],
          [t('Result code'), row.code && <code key="code">{row.code}</code>],
        ]}
      />
      {row.code && label(row.code) !== row.code && <p>{label(row.code)}</p>}
      <Terms row={row} />
    </>
  );
}

export function Receipt({
  value,
  enabled,
  close,
}: {
  value: TransferAttempt;
  enabled: boolean;
  close: () => void;
}) {
  const { t, label } = useLocale();
  const query = useTransferRecord(value);
  const attempt = mergeTransfer(value, query.data);
  const { receipt, result, conflict } = attempt;
  const row = result ?? receipt;
  const original = value.terms ?? value.result ?? value.receipt;
  const stale = !!(
    result &&
    query.data &&
    BigInt(query.data.journalVersion) < BigInt(result.journalVersion)
  );
  const unsaved = receipt?.venueId !== result?.venueId ? receipt?.venueId : undefined;
  return (
    <Modal title={t('Transfer result')} onClose={close}>
      <div className="stack">
        {value.pending && (
          <p role="status">{t('Waiting for the gateway. Do not send another transfer.')}</p>
        )}
        {conflict ? (
          <Notice tone="danger" title={t('Conflicting transfer details')} announce>
            <p>
              {t(
                'The response does not match the original request. Keep the ID and check the original terms. Do not send again.',
              )}
            </p>
          </Notice>
        ) : (
          value.failure &&
          !row && (
            <>
              <Notice tone="danger" title={t('No verified result')} announce>
                {value.reason && <p>{label(value.reason)}</p>}
                {t('Do not resubmit. Verify the original request ID.')}
              </Notice>
              <p>
                {t(
                  'Keep this request ID. A missing record after an interrupted request does not prove that no transfer was sent.',
                )}
              </p>
            </>
          )
        )}
        {(conflict || !row) &&
          (original ? (
            <>
              <h3>{t('Original terms')}</h3>
              <Terms row={original} />
            </>
          ) : (
            <RequestID id={value.id} />
          ))}
        {receipt &&
          (conflict ||
            !result ||
            (outstanding(result) && (result.code === 'dispatch_unconfirmed' || !!unsaved))) && (
            <Notice tone="warning" title={t('Receipt not saved')}>
              <p>
                {t('Keep the original receipt and verify it at the exchange. Do not resubmit.')}
              </p>
              {receipt.venueId && (conflict || receipt.venueId !== row?.venueId) && (
                <CopyButton display="code" value={receipt.venueId} label={t('Copy exchange ID')} />
              )}
            </Notice>
          )}
        <div className="between">
          <h3>{t('Local journal')}</h3>
          <Refresh
            queries={[query]}
            label={t('Read local record')}
            unverified={stale || conflict}
          />
        </div>
        <QueryNotice query={query} label={t('Local record')} />
        {!conflict && stale && (
          <Notice tone="warning" announce>
            {t('An older journal response was received. Keeping the last verified result.')}
          </Notice>
        )}
        {!conflict && row && (
          <Outcome row={row} enabled={enabled && !value.pending} unsaved={unsaved} />
        )}
      </div>
    </Modal>
  );
}

export function Journal({
  provider,
  open,
}: {
  provider: string;
  open: (value: TransferAttempt) => void;
}) {
  const ui = useLocale();
  const { t } = ui;
  const searchField = useRef<HTMLInputElement>(null);
  const [search, edit] = useState('');
  const [request, type] = useState('');
  const [error, setError] = useState<string>();
  const [filter, setFilter] = useState<TransferFilter>({ offset: 0, limit: 25 });
  function apply(patch: TransferFilter) {
    setFilter({ ...filter, offset: 0, q: search.trim() || undefined, ...patch });
  }
  const inbox = useTransferInbox();
  const q = useTransferIndex(filter);
  // A list read has already been reconciled with the tab inbox. Show
  // amount, account, time and state from one instruction, never a new
  // status beside someone else's terms from the cached page.
  const items = q.data?.transfers.map((record) => {
    const attempt: TransferAttempt = inbox?.entries[record.id] ?? { id: record.id, result: record };
    const reference = attempt.result ?? attempt.receipt;
    const moved = !attempt.conflict && reference && !matchesTransferState(reference, filter.state);
    return { attempt, reference, instruction: attempt.terms ?? reference, moved };
  });
  const rows = items?.filter((item) => !item.moved);
  const moved = items?.filter((item) => item.moved) ?? [];
  const verified = !moved.length && !q.error && q.fetchStatus !== 'paused';
  return (
    <section className="sheet">
      <div className="inset stack">
        <div className="between">
          <h2>{t('Transfer journal')}</h2>
          <Refresh queries={[q]} unverified={!verified} label={t('Reload local journal')} />
        </div>
        <p className="hint">
          {t(
            'Search the complete local history. Reading the journal does not contact the exchange.',
          )}
        </p>
        <form
          className="filter-row"
          noValidate
          onSubmit={(e) => {
            e.preventDefault();
            const id = request.trim().toLowerCase();
            if (!/^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/.test(id)) {
              setError('Enter the complete request ID.');
              focusInvalid(e.currentTarget);
              return;
            }
            open(items?.find((row) => row.attempt.id === id)?.attempt ?? { id });
          }}
        >
          <Field
            label={t('Find by request ID')}
            autoComplete="off"
            value={request}
            error={error}
            onChange={(e) => {
              type(e.target.value);
              setError(undefined);
            }}
          />
          <Button type="submit" variant="outline">
            {t('Read local record')}
          </Button>
        </form>
        <form
          className="filter-row"
          onSubmit={(e) => {
            e.preventDefault();
            apply({});
          }}
        >
          <Field
            ref={searchField}
            type="search"
            label={t('Provider, account, asset or ID')}
            autoComplete="off"
            value={search}
            onChange={(e) => edit(e.target.value)}
          />
          <SelectField
            label={t('State')}
            value={filter.state ?? ''}
            onChange={(e) =>
              apply({ state: (e.target.value || undefined) as TransferFilter['state'] })
            }
          >
            <option value="">{t('All states')}</option>
            <option value="unresolved">{t('All unresolved')}</option>
            <option value="pending">{t('Pending')}</option>
            <option value="unknown">{t('Unconfirmed')}</option>
            <option value="succeeded">{t('Succeeded')}</option>
            <option value="failed">{t('Failed')}</option>
          </SelectField>
          <Button type="submit" variant="outline">
            {t('Search')}
          </Button>
        </form>
        <div className="cluster">
          {filter.q && <code>{filter.q}</code>}
          {filter.provider && (
            <span role="status">
              {t('Journal connection: {name}', { name: resourceLabel(filter.provider) })}
            </span>
          )}
          {provider && provider !== filter.provider && (
            <Button
              variant="link"
              onClick={() => {
                apply({ provider });
                searchField.current?.focus();
              }}
            >
              {t('Filter to {name}', { name: resourceLabel(provider) })}
            </Button>
          )}
          {(filter.state || filter.q || filter.provider) && (
            <Button
              variant="link"
              onClick={() => {
                edit('');
                setFilter({ offset: 0, limit: filter.limit });
                searchField.current?.focus();
              }}
            >
              {t('Clear filters')}
            </Button>
          )}
        </div>
        <QueryNotice query={q} label={t('Transfer journal')} />
        {moved.length > 0 && (
          <Notice tone="warning" title={t('No longer in this filter')} announce>
            <p>
              {t(
                'Newer results have changed this page. Reload the journal to check the latest matches.',
              )}
            </p>
            <ul className="divide">
              {moved.map(({ attempt, reference }) => (
                <li className="between" key={attempt.id}>
                  <Button variant="link" onClick={() => open(attempt)}>
                    <code>{attempt.id}</code>
                  </Button>
                  <State value={reference!.state} />
                </li>
              ))}
            </ul>
          </Notice>
        )}
      </div>
      <Pagination
        label={t('Transfer journal')}
        offset={filter.offset ?? 0}
        limit={filter.limit ?? 25}
        result={
          q.data && verified ? { count: q.data.transfers.length, more: q.data.more } : undefined
        }
        onChange={(offset, limit) => setFilter({ ...filter, offset, limit })}
      >
        {rows && (rows.length > 0 || verified) && (
          <Records
            items={rows}
            identify={(r) => r.attempt.id}
            label={t('Transfer journal')}
            dense
            empty={
              <Empty
                title={t(
                  filter.q || filter.state || filter.provider
                    ? 'No matching transfers.'
                    : 'No recent transfer records.',
                )}
              />
            }
            columns={[
              {
                title: t('Request ID'),
                width: '31%',
                cell: ({ attempt, reference }) => (
                  <>
                    <Button variant="link" className="text-start" onClick={() => open(attempt)}>
                      <code>{attempt.id}</code>
                    </Button>
                    {reference && (
                      <span className="hint block">
                        {t('Requested')}: <Timestamp value={reference.requested} />
                      </span>
                    )}
                  </>
                ),
              },
              {
                title: t('Account') + ' · ' + t('Direction'),
                cell: ({ instruction }) =>
                  instruction ? (
                    <>
                      {venueName(instruction.venue)} · {resourceLabel(instruction.provider)}
                      <code className="hint block">{instruction.account}</code>
                      <span className="block">
                        {wallet(instruction.from, ui)} → {wallet(instruction.to, ui)}
                      </span>
                    </>
                  ) : (
                    t('Not reported')
                  ),
              },
              {
                title: t('State'),
                width: '9.25rem',
                cell: ({ attempt, reference }) =>
                  attempt.conflict ? (
                    <span className="warning">{t('Conflicting transfer details')}</span>
                  ) : (
                    <State value={reference?.state ?? 'unknown'} />
                  ),
              },
              {
                title: t('Amount'),
                width: '29%',
                numeric: true,
                cell: ({ instruction, attempt }) => (
                  <>
                    {attempt.conflict && (
                      <span className="hint block font-sans">{t('Original terms')}</span>
                    )}
                    {instruction ? (
                      <span>
                        {ui.amount(instruction.amount)} {instruction.asset}
                      </span>
                    ) : (
                      t('Not reported')
                    )}
                  </>
                ),
              },
            ]}
          />
        )}
      </Pagination>
    </section>
  );
}
