'use client';
import { useExpired } from '@/lib/hooks/use-clock';
import { useLocale } from '@/components/providers/locale-provider';

import { useId, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import {
  AlertCircle,
  ArrowLeft,
  Check,
  CheckCircle2,
  Copy,
  Info,
  RefreshCw,
  TriangleAlert,
} from 'lucide-react';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import type { UseQueryResult } from '@tanstack/react-query';
import {
  ApiError,
  extractUsageConflictDetails,
  isUnverifiedContext,
  transferReviewProblem,
  MissingRestoreReceipt,
  MissingOperationReceipt,
} from '@/lib/api/errors';
import { asDate, errorText, instanceHref, shortHash, resourceLabel } from '@/lib/display';
import { cn } from '@/lib/utils';
import { useAccess } from './access';
import { Button } from './ui/button';

export type QueryState = Pick<
  UseQueryResult,
  | 'dataUpdatedAt'
  | 'error'
  | 'fetchStatus'
  | 'failureCount'
  | 'isPending'
  | 'isFetching'
  | 'refetch'
>;

export function Heading({
  title,
  back,
  children,
  subtitle,
}: {
  title: string;
  back?: [string, string];
  children?: ReactNode;
  subtitle?: ReactNode;
}) {
  return (
    <div className="page-head">
      <div className="stack-sm">
        {back && (
          <Link className="return" href={back[0]}>
            <ArrowLeft aria-hidden />
            {back[1]}
          </Link>
        )}
        <h1>{title}</h1>
        {subtitle && <div className="measure muted">{subtitle}</div>}
      </div>
      {children && <div className="page-actions">{children}</div>}
    </div>
  );
}

export function Loading({ label = 'view' }: { label?: string }) {
  const { t, label: translated } = useLocale();
  return (
    <div className="pending" role="status">
      {t('Loading {name}…', { name: translated(label) })}
      <span aria-hidden className="skeleton" />
      <span aria-hidden className="skeleton" />
    </div>
  );
}

export function Empty({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="empty">
      <strong>{title}</strong>
      {children}
    </div>
  );
}

export function Notice({
  title,
  tone = 'info',
  children,
  announce = false,
}: {
  title?: ReactNode;
  tone?: 'warning' | 'danger' | 'info' | 'success';
  children?: ReactNode;
  announce?: boolean;
}) {
  const Icon = { danger: AlertCircle, warning: TriangleAlert, info: Info, success: CheckCircle2 }[
    tone
  ];
  return (
    <div
      className={cn('notice', tone)}
      role={announce ? (tone === 'danger' ? 'alert' : 'status') : undefined}
    >
      <Icon aria-hidden />
      <div className="stack-sm">
        {title && <strong>{title}</strong>}
        {children}
      </div>
    </div>
  );
}

export function Failure({
  error,
  title = 'Request failed',
  retry,
  write = false,
}: {
  error: unknown;
  title?: string;
  retry?: () => void;
  write?: boolean;
}) {
  const { t, label, problem } = useLocale();

  const access = useAccess();
  if (!error) return null;
  if (error instanceof MissingOperationReceipt)
    return (
      <Notice tone="warning" title={t('Action not confirmed')} announce>
        <p>{problem(error.message)}</p>
      </Notice>
    );
  if (error instanceof MissingRestoreReceipt)
    return (
      <Notice tone="danger" title={t('No restore receipt')} announce>
        <p>
          {t(
            'The change may already be in effect. Do not send it again. Read the current context and check the order journal before a new review.',
          )}
        </p>
      </Notice>
    );
  if (
    isUnverifiedContext(error) &&
    error instanceof ApiError &&
    error.payload?.error === 'context_change_unverified'
  )
    return (
      <Notice tone="danger" title={t('Configuration write unverified')} announce>
        <p>{t('Check the database before restarting the gateway. Do not repeat this change.')}</p>
      </Notice>
    );
  if (isUnverifiedContext(error))
    return (
      <Notice tone="danger" title={t('Restore outcome unverified')} announce>
        <p>{t('Do not retry the restore. Verify the database before restarting the gateway.')}</p>
      </Notice>
    );
  const transfer = transferReviewProblem(error);
  if (transfer)
    return (
      <Notice
        tone="danger"
        announce
        title={t(
          transfer === 'changed'
            ? 'Review transfers again'
            : transfer === 'availability'
              ? 'Cannot verify transfer availability'
              : 'Cannot read the transfer journal',
        )}
      >
        <p>
          {t(
            transfer === 'changed'
              ? 'The unresolved requests changed. Close this confirmation and review the affected connections again.'
              : 'No changes were made. Check the gateway and read the journal again before continuing.',
          )}
        </p>
        {retry && transfer !== 'changed' && (
          <div>
            <Button type="button" variant="outline" onClick={retry}>
              {t('Retry journal check')}
            </Button>
          </div>
        )}
      </Notice>
    );
  const blocked = extractUsageConflictDetails(error);
  const status = error instanceof ApiError ? error.status : undefined;
  return (
    <Notice tone="danger" title={label(title)} announce>
      <p>{problem(errorText(error))}</p>
      {blocked?.instances?.length ? (
        <ul>
          {blocked.instances.map((id) => (
            <li key={id}>
              <Link href={instanceHref(id)}>{resourceLabel(id)}</Link>
            </li>
          ))}
        </ul>
      ) : null}
      {write && (!status || status >= 500) && (
        <p>
          {t(
            'Check the latest gateway state before retrying. Some changes may already be in effect.',
          )}
        </p>
      )}
      {status === 401 && (
        <div>
          <Button variant="outline" onClick={access.open}>
            {t('Open Access')}
          </Button>
        </div>
      )}
      {retry && (
        <div>
          <Button variant="outline" onClick={retry}>
            {t('Retry request')}
          </Button>
        </div>
      )}
    </Notice>
  );
}

type QueryProps = { query: QueryState; label: string };
// For secondary requests whose loading state is already shown in a
// combined Refresh indicator or the value slot itself.
export function QueryProblem({ query, label }: QueryProps) {
  const { t } = useLocale();

  if (query.fetchStatus === 'paused')
    return (
      <Notice tone="warning" title={t('{name} offline', { name: label })} announce>
        <p>
          {query.dataUpdatedAt
            ? t('Showing the last response. Reconnect to refresh.')
            : t('Reconnect to refresh.')}
        </p>
      </Notice>
    );
  if (query.failureCount > 0 && query.isFetching && !query.error) {
    return (
      <Notice tone="warning" announce>
        {t('Could not refresh {name}. Trying again…', { name: label })}
      </Notice>
    );
  }
  if (query.error)
    return (
      <Failure
        title={t(
          query.dataUpdatedAt
            ? '{name} update failed. Showing the last response.'
            : '{name} unavailable',
          { name: label },
        )}
        error={query.error}
        retry={() => void query.refetch()}
      />
    );
  return null;
}
export function QueryNotice({ query, label }: QueryProps) {
  if (query.isPending && query.fetchStatus !== 'paused')
    return <Loading label={label.toLowerCase()} />;
  return <QueryProblem query={query} label={label} />;
}

function RefreshAge({
  stamp,
  maxAge,
  unverified,
}: {
  stamp: number;
  maxAge: number;
  unverified: boolean;
}) {
  const { t, date } = useLocale();

  const stale = useExpired(stamp, maxAge);
  const displayed = stale ? stamp + maxAge : stamp;
  const iso = asDate(displayed)!;
  return (
    <span className="freshness" data-stale={stale || unverified}>
      {stale ? t('Stale since') : unverified ? t('Last read') : t('Checked')}{' '}
      <time dateTime={iso} title={iso}>
        {date(displayed, 'time')} UTC
      </time>
    </span>
  );
}

export function Refresh({
  queries,
  label: source,
  maxAge = 60_000,
  unverified = false,
}: {
  queries: QueryState[];
  label?: string;
  maxAge?: number;
  unverified?: boolean;
}) {
  const { t } = useLocale();
  const label = source ?? t('Refresh data');
  const stamp = Math.min(...queries.map((query) => query.dataUpdatedAt));
  const pending = queries.some((query) => query.isFetching);
  return (
    <div className="cluster query-refresh">
      {stamp > 0 ? (
        <RefreshAge
          stamp={stamp}
          maxAge={maxAge}
          unverified={
            unverified ||
            queries.some((q) => !!q.error || q.failureCount > 0 || q.fetchStatus === 'paused')
          }
        />
      ) : (
        <span className="freshness" role="status">
          {pending ? t('Checking…') : t('Not checked')}
        </span>
      )}
      <Button
        size="icon"
        variant="outline"
        aria-label={label}
        title={label}
        disabled={pending}
        aria-busy={pending}
        onClick={() => queries.forEach((query) => void query.refetch())}
      >
        <RefreshCw aria-hidden className={cn(pending && 'requesting')} />
      </Button>
    </div>
  );
}

export function Timestamp({ value }: { value?: string | number }) {
  const { date, t } = useLocale();
  const iso = asDate(value);
  return iso ? (
    <time className="mono" dateTime={iso}>
      {date(new Date(iso))}
    </time>
  ) : (
    <span className="hint">{t('Not reported')}</span>
  );
}

export function CopyButton({
  value,
  label: source,
  display = 'button',
}: {
  value: string;
  label?: string;
  display?: 'button' | 'icon' | 'code' | 'digest';
}) {
  const { t } = useLocale();
  const id = useId();
  const compact = display !== 'button';
  const inline = display === 'code' || display === 'digest';
  const label = source ?? t('Copy value');
  const [state, setState] = useState<'ready' | 'pending' | 'copied' | 'failed'>('ready');
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const [target, setTarget] = useState(value);
  const generation = useRef(0);
  if (target !== value) {
    setTarget(value);
    setState('ready');
  }
  useLayoutEffect(
    () => () => {
      generation.current++;
      clearTimeout(timer.current);
    },
    [value],
  );
  async function copy() {
    if (state === 'pending') return;
    const ticket = generation.current;
    clearTimeout(timer.current);
    setState('pending');
    try {
      await navigator.clipboard.writeText(value);
      if (ticket !== generation.current) return;
      setState('copied');
      timer.current = setTimeout(() => setState('ready'), 1800);
    } catch {
      if (ticket === generation.current) setState('failed');
    }
  }
  return (
    <span className={cn('cluster', inline && 'copy-code')}>
      {inline && (
        <code title={value} id={id}>
          {display === 'digest' ? shortHash(value) : value}
        </code>
      )}
      <Button
        aria-describedby={inline ? id : undefined}
        variant={compact ? 'ghost' : 'outline'}
        size={compact ? 'icon' : 'sm'}
        title={label}
        aria-label={label}
        onClick={copy}
        aria-disabled={state === 'pending'}
      >
        {state === 'copied' ? <Check aria-hidden /> : <Copy aria-hidden />}
        {!compact && label}
      </Button>
      <span className={state === 'failed' ? 'danger text-sm' : 'sr-only'} role="status">
        {state === 'copied' ? (
          t('Copied')
        ) : state === 'failed' ? (
          <>
            <strong className="block">{t('Copy failed')}</strong>
            {t('Clipboard API unavailable or blocked. Select the text and copy it manually.')}
          </>
        ) : (
          ''
        )}
      </span>
      {state === 'failed' && compact && (
        <label className="manual-copy stack-sm">
          {t('Value to copy manually')}
          <textarea
            readOnly
            rows={4}
            value={value}
            spellCheck={false}
            autoCorrect="off"
            autoCapitalize="none"
            onFocus={({ currentTarget: field }) => {
              // WebKit can reset a read-only selection as keyboard focus settles.
              requestAnimationFrame(() => {
                if (field === document.activeElement && field.selectionStart === field.selectionEnd)
                  field.select();
              });
            }}
          />
        </label>
      )}
    </span>
  );
}

export function Digest({ value, full = false }: { value: string; full?: boolean }) {
  const { t } = useLocale();

  return <CopyButton display={full ? 'code' : 'digest'} value={value} label={t('Copy hash')} />;
}
