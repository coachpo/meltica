'use client';

import { useLayoutEffect, useRef } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import type { TaskLaunch } from '@/lib/api/errors';
import { lookupTask } from '@/lib/api/markets';
import { queryKeys } from '@/lib/hooks/query-keys';
import { dismissTask, foundTask, useTaskReceipts } from '@/lib/hooks/use-task-receipts';
import { feedName, runHref } from '@/lib/markets';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useLocale } from '@/components/providers/locale-provider';
import { Button } from '@/components/ui/button';
import { Notice } from '@/components/feedback';

function isRun(launch: TaskLaunch) {
  return launch.kind === 'paper' || launch.kind === 'backtest';
}

export function TaskReceipts({ group }: { group: 'archive' | 'lab' }) {
  const entries = useTaskReceipts();
  return entries
    .filter((r) => isRun(r.launch) === (group === 'lab'))
    .map((r) => <LaunchRecovery key={r.launch.launchId} launch={r.launch} />);
}

// An empty lookup may precede worker registration or follow a restart.
// Never infer that the original launch failed or submit another request.
export function LaunchRecovery({ launch, close }: { launch: TaskLaunch; close?: () => void }) {
  const ui = useLocale();
  const { t, date } = ui;
  const client = useQueryClient();
  const uid = launch.launchId;
  const job = useTaskReceipts().find((r) => r.launch.launchId === uid)?.taskId;
  const search = useRef<HTMLButtonElement>(null);
  const target = useRef<HTMLAnchorElement>(null);
  const follow = useRef(false);
  useLayoutEffect(() => {
    if (job && follow.current) {
      follow.current = false;
      target.current?.focus();
    }
  }, [job]);
  const find = useMutation({
    mutationFn: lookupTask,
    retry: 0,
    onSuccess: (found) => {
      if (!found) return;
      follow.current = document.activeElement === search.current;
      foundTask(uid, found.id);
      void client.invalidateQueries({ queryKey: queryKeys.jobs() });
      if (isRun(launch)) void client.invalidateQueries({ queryKey: queryKeys.simulationIndex() });
    },
  });
  const task = {
    paper: 'Paper session',
    backtest: 'Backtest',
    history: 'Download public history',
    record: 'Continuous recording',
  } as const;
  const run = isRun(launch);
  const win = launch.window;
  function clear() {
    dismissTask(uid);
    close?.();
  }
  return (
    <Notice
      announce
      tone={job ? 'success' : 'warning'}
      title={t(job ? 'Task receipt recovered' : 'Task start not confirmed')}
    >
      <strong>
        {t(task[launch.kind])} · {win.key} · {feedName(win.feed, ui)}
      </strong>
      {win.to > 0 && (
        <span>
          {date(win.from)} – {date(win.to)}
        </span>
      )}
      <span>
        {t('Launch ID')}: <code>{uid}</code>
      </span>
      {job ? (
        <div className="cluster">
          <Link
            href={run ? runHref(job) : '/markets/archive?task=' + encodeURIComponent(job)}
            ref={target}
            onNavigate={clear}
          >
            {t('Task ID')}: {job}
          </Link>
          <Button size="sm" variant="outline" onClick={clear}>
            {t('Close')}
          </Button>
        </div>
      ) : (
        <>
          <p>
            {t(
              'The task may already be running. Look up the original launch instead of submitting it again.',
            )}
          </p>
          <div className="cluster">
            <Button
              ref={search}
              variant="outline"
              aria-disabled={find.isPending}
              aria-busy={find.isPending}
              onClick={() => {
                if (!find.isPending) find.mutate(launch);
              }}
            >
              {t(find.isPending ? 'Checking…' : 'Find original task')}
            </Button>
            <Link href={run ? '/lab' : '/markets/archive#collection-tasks'} onNavigate={close}>
              {t(run ? 'Run history' : 'Active tasks')}
            </Link>
          </div>
          {find.isSuccess && (
            <p>
              {t(
                'Not found in recent tasks. A gateway restart or a newer task may have removed the receipt.',
              )}
            </p>
          )}
          {find.isError && <p>{t('Task lookup unavailable. The start is still unconfirmed.')}</p>}
          {(find.isSuccess || find.isError) && (
            <div className="stack-sm">
              <p>
                {t(
                  'Only clear this notice after checking the original task. This does not stop or restart it.',
                )}
              </p>
              <div>
                <Button variant="outline" size="sm" onClick={clear}>
                  {t('I checked the task · clear notice')}
                </Button>
              </div>
            </div>
          )}
        </>
      )}
    </Notice>
  );
}
