'use client';
import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useLocale } from '@/components/providers/locale-provider';
import { useStopJobMutation } from '@/lib/hooks/use-markets';
import { Modal } from '@/components/modal';
import type { MarketJob, MarketJobs, MarketSpan } from '@/lib/types';
import { archiveHref, feedName, feedPhase, runHref } from '@/lib/markets';
import { Button } from '@/components/ui/button';
import { Status } from '@/components/states';
import { Facts, Records } from '@/components/records';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { Empty, Notice, Timestamp, QueryNotice, type QueryState } from '@/components/feedback';
import { SpanText } from './period';

export function TaskState({ state }: { state: string }) {
  const ui = useLocale();
  const { t } = ui;
  const tone =
    state === 'failed' || state === 'halted'
      ? 'alert'
      : ['partial', 'save_unverified', 'reconnecting', 'suspended', 'repairing', 'stale'].includes(
            state,
          )
        ? 'warn'
        : ['complete', 'running', 'streaming'].includes(state)
          ? 'ok'
          : 'neutral';
  return (
    <Status tone={tone}>
      {state === 'waiting'
        ? t('Waiting for data')
        : state === 'save_unverified'
          ? t('Save not confirmed')
          : feedPhase(state, ui)}
    </Status>
  );
}
export function StopTask({
  task,
  context,
}: {
  task: Pick<MarketJob, 'id' | 'kind' | 'window' | 'started' | 'state'>;
  context?: string;
}) {
  const { id, window, kind, started, state } = task;
  const ui = useLocale();
  const { t } = ui;
  const [open, show] = useState(false);
  const stop = useStopJobMutation();
  if (state === 'saving') return null;
  const action = t(
    kind === 'paper'
      ? 'Stop session'
      : kind === 'backtest'
        ? 'Stop backtest'
        : kind === 'record'
          ? 'Stop recording'
          : 'Stop download',
  );
  return (
    <>
      <Button
        variant="outline"
        size="sm"
        aria-label={
          context ? (stop.isSuccess ? t('Stop requested') : action) + ' · ' + context : undefined
        }
        onClick={() => show(true)}
        disabled={stop.isPending || stop.isSuccess}
      >
        {stop.isSuccess ? t('Stop requested') : action}
      </Button>
      {open && (
        <ConfirmDialog
          title={action}
          action={action}
          summary={
            <>
              <span className="mono">{window.key}</span> · {feedName(window.feed, ui)}
            </>
          }
          onClose={() => show(false)}
          onConfirm={(beforeSend) => stop.mutateAsync({ id, beforeSend })}
        >
          <p>
            {t('Started')}: <Timestamp value={started} />
          </p>
          {window.from > 0 && (
            <p>
              {t('Requested range')}: <SpanText span={window} />
            </p>
          )}
          <p>
            {t('Task ID')}: <code>{id}</code>
          </p>
          {kind === 'paper' && state === 'settling' && (
            <Notice tone="warning" announce>
              {t(
                'Trading has ended. Waiting for the exchange settlement value. Stopping now leaves the simulation unsettled.',
              )}
            </Notice>
          )}
          <p>
            {t(
              kind === 'paper' || kind === 'backtest'
                ? 'Matching stops and open simulated orders close. This does not affect gateway orders.'
                : 'Stops this task, keeping all rows already saved. You can resume missing intervals later.',
            )}
          </p>
        </ConfirmDialog>
      )}
    </>
  );
}

export function GapList({
  gaps,
  quoteAge,
  repairs = false,
  receipt = false,
}: {
  gaps: MarketSpan[];
  quoteAge?: number;
  repairs?: boolean;
  receipt?: boolean;
}) {
  const { t, amount } = useLocale();
  if (!gaps.length) return null;
  const rows = (
    <Records
      items={gaps}
      labelRowHeader
      label={t(repairs ? 'Pending repairs' : 'Unverified intervals')}
      identify={(row) => row.from + '-' + row.to}
      pageSize={10}
      dense
      columns={[
        { title: t('Start · inclusive'), cell: (row) => <Timestamp value={row.from} /> },
        { title: t('End · exclusive'), cell: (row) => <Timestamp value={row.to} /> },
      ]}
    />
  );
  return (
    <div className="stack-sm">
      <Notice
        tone="warning"
        title={t(repairs ? 'Pending repairs: {count}' : 'Unverified intervals: {count}', {
          count: gaps.length,
        })}
      >
        <p>
          {quoteAge !== undefined
            ? t(
                'The feed disconnected, skipped events or went more than {age} ms without a fresh trade. A trade at the boundary may still be valid.',
                { age: amount(quoteAge) },
              )
            : receipt
              ? t(
                  'These intervals were unverified when this task ended. View current data to see what remains.',
                )
              : t(
                  'Data may be missing, even if some trades are present. Times are UTC, start included and end excluded.',
                )}
        </p>
      </Notice>
      {quoteAge !== undefined ? (
        <details>
          <summary>{t('Inspect unverified intervals · UTC')}</summary>
          {rows}
        </details>
      ) : (
        rows
      )}
    </div>
  );
}

function TaskCoverage({ job }: { job: MarketJob }) {
  const { t } = useLocale();
  const recording = job.kind === 'record';
  if (!recording && job.kind !== 'history') return job.gaps && <GapList gaps={job.gaps} />;
  if (job.gaps === null)
    return job.finished ? (
      <Notice tone="warning">{t('Coverage unknown. Read local data to check for gaps.')}</Notice>
    ) : (
      <p className="hint">{t('Coverage pending')}</p>
    );
  if (job.gaps.length > 0)
    return <GapList gaps={job.gaps} repairs={recording} receipt={!!job.finished} />;
  return <p className="hint">{t(recording ? 'No pending repairs' : 'No gaps at last check')}</p>;
}

type TaskQuery = QueryState & { data?: MarketJobs };

function TaskReceipt({ id, query, leave }: { id: string; query: TaskQuery; leave?: () => void }) {
  const ui = useLocale();
  const { t, amount, problem } = ui;
  const job = query.data?.jobs.find((j) => j.id === id);
  const latest = job?.latest;
  return (
    <>
      <QueryNotice query={query} label={t('Task details')} />
      {job ? (
        <div className="stack">
          <div className="between">
            <div>
              <strong className="mono">{job.window.key}</strong>
              <p className="hint">
                {taskKind(job.kind, ui)} · {feedName(job.window.feed, ui)}
              </p>
            </div>
            <TaskState state={job.state} />
          </div>
          <div className="between">
            <TaskLink job={job} leave={leave} />
            {!job.finished && <StopTask key={job.id} task={job} />}
          </div>
          {job.message && <p className="warning">{problem(job.message)}</p>}
          <Facts
            rows={[
              [
                t('Time range · UTC'),
                job.window.from ? <SpanText key="range" span={job.window} /> : t('Continuous'),
              ],
              ...(job.feedState
                ? [[t('Public feed'), feedPhase(job.feedState, ui)] as [string, string]]
                : []),
              [t('Received'), amount(job.received)],
              [t('Written'), amount(job.written)],
              [t('Updated'), <Timestamp key="update" value={job.updated} />],
            ]}
          />
          <TaskCoverage job={job} />
          <Facts
            rows={[
              [t('Task ID'), <code key="id">{job.id}</code>],
              ...(job.launchId
                ? [
                    [t('Launch ID'), <code key="launch">{job.launchId}</code>] as [
                      string,
                      React.ReactNode,
                    ],
                  ]
                : []),
              [t('Started'), <Timestamp key="start" value={job.started} />],
              [t('Pages and frames'), amount(job.pages)],
              [t('Reconnects'), amount(job.reconnects)],
              [t('Repairs'), amount(job.repairs)],
              [
                t('Latest event'),
                latest ? <Timestamp key="last" value={latest.time} /> : t('Not reported'),
              ],
              [t('Sequence'), latest?.sequence],
              [t('Source'), latest?.origin],
            ]}
          />
        </div>
      ) : query.fetchStatus === 'idle' && !query.error ? (
        <Notice tone="warning">
          <code>{id}</code>
          <p>
            {t(
              'Not found in recent tasks. A gateway restart or a newer task may have removed the receipt.',
            )}
          </p>
        </Notice>
      ) : null}
    </>
  );
}

export function CollectionTask({ id, query }: { id: string; query: TaskQuery }) {
  const { t } = useLocale();
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    heading.current?.focus();
  }, [id]);
  return (
    <section className="sheet inset stack" aria-label={t('Collection task')}>
      <div className="between">
        <h2 ref={heading} tabIndex={-1}>
          {t('Collection task')}
        </h2>
        <Link href="/markets/archive">{t('Close details')}</Link>
      </div>
      <TaskReceipt id={id} query={query} />
    </section>
  );
}

// Own selection above both lists. A background refresh can move the task
// into completed history while the operator is inspecting it.
export function useTaskInspector(query: TaskQuery) {
  const { t } = useLocale();
  const [id, select] = useState<string>();
  const returning = useRef(false);
  useLayoutEffect(() => {
    if (id || !returning.current) return;
    returning.current = false;
    if (document.activeElement === document.body) {
      (document.getElementById('collection-tasks') ?? document.getElementById('work'))?.focus();
    }
  }, [id]);
  return {
    inspect: select,
    dialog: id ? (
      <Modal
        title={t('Task details')}
        onClose={() => {
          returning.current = true;
          select(undefined);
        }}
      >
        <TaskReceipt id={id} query={query} leave={() => select(undefined)} />
      </Modal>
    ) : null,
  };
}

function taskKind(kind: string, ui: ReturnType<typeof useLocale>) {
  switch (kind) {
    case 'record':
      return ui.t('Continuous recording');
    case 'history':
      return ui.t('Download public history');
    case 'backtest':
      return ui.t('Backtest');
    case 'paper':
      return ui.t('Paper session');
    default:
      return ui.label(kind);
  }
}
function target(job: MarketJob, ui: ReturnType<typeof useLocale>) {
  return [job.window.key, feedName(job.window.feed, ui), job.id.slice(0, 8)].join(' · ');
}

function TaskLink({
  job,
  inList,
  leave,
}: {
  job: MarketJob;
  inList?: boolean;
  leave?: () => void;
}) {
  const ui = useLocale();
  const report = job.kind === 'backtest' || job.kind === 'paper';
  const text = ui.t(report ? 'Simulation report' : 'View current data');
  return (
    <Link
      href={report ? runHref(job.id) : archiveHref(job.window)}
      aria-label={inList ? text + ' · ' + target(job, ui) : undefined}
      onNavigate={leave}
    >
      {text}
    </Link>
  );
}

export function TaskList({
  jobs,
  finished = false,
  inspect,
}: {
  jobs: MarketJob[];
  finished?: boolean;
  inspect: (id: string) => void;
}) {
  const ui = useLocale();
  const { t, amount } = ui;
  if (!jobs.length)
    return (
      <Empty
        title={t(
          finished ? 'No recent tasks in this gateway process.' : 'No active collection tasks.',
        )}
      />
    );
  return (
    <Records
      items={jobs}
      label={t(finished ? 'Recent tasks' : 'Active tasks')}
      identify={(j) => j.id}
      pageSize={10}
      dense
      columns={[
        {
          title: t('Market task'),
          width: '29%',
          cell: (j) => (
            <>
              <Button
                variant="link"
                aria-label={target(j, ui) + ' · ' + t('Task details')}
                aria-haspopup="dialog"
                onClick={() => inspect(j.id)}
              >
                {j.window.key}
              </Button>
              <div className="hint">
                {taskKind(j.kind, ui)} · {feedName(j.window.feed, ui)}
              </div>
              <code className="hint">{j.id.slice(0, 8)}</code>
            </>
          ),
        },
        { title: t('Started'), width: '19%', cell: (j) => <Timestamp value={j.started} /> },
        {
          title: t('Progress'),
          width: '14%',
          cell: (j) => (
            <>
              <TaskState state={j.state} />
              {j.gaps && j.gaps.length > 0 && (
                <div className="hint">
                  {t(j.kind === 'record' ? 'Pending repairs: {count}' : 'Gaps: {count}', {
                    count: j.gaps.length,
                  })}
                </div>
              )}
              {j.finished && j.gaps === null && ['history', 'record'].includes(j.kind) && (
                <div className="warning">{t('Coverage unknown')}</div>
              )}
            </>
          ),
        },
        { title: t('Received'), numeric: true, cell: (j) => amount(j.received) },
        { title: t('Written'), numeric: true, cell: (j) => amount(j.written) },
        {
          title: t('Actions'),
          width: '18%',
          cell: (j) => (
            <div className="cluster">
              <TaskLink job={j} inList />
              {!j.finished && <StopTask task={j} context={target(j, ui)} />}
            </div>
          ),
        },
      ]}
    />
  );
}
