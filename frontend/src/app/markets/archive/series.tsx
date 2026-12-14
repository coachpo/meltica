'use client';
import { useState, useRef } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { queryKeys } from '@/lib/hooks/query-keys';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useLocale } from '@/components/providers/locale-provider';
import type {
  MarketInstrument,
  MarketSpan,
  MarketWindow,
  MarketSummary,
  MarketJob,
} from '@/lib/types';
import {
  activeListing,
  archiveHref,
  asPeriod,
  feedName,
  isStream,
  isSignal,
  marketHref,
  readPeriod,
  recentRange,
  references,
  sameSeries,
  seriesRange,
  simulationHref,
} from '@/lib/markets';
import { MissingTaskReceipt } from '@/lib/api/errors';
import { acknowledgeTask, useLaunchBlocked, retainTask } from '@/lib/hooks/use-task-receipts';
import { useCaptureMutation } from '@/lib/hooks/use-markets';
import { Button } from '@/components/ui/button';
import { CheckField, SelectField, FormError, focusInvalid } from '@/components/fields';
import { MarketModel, ListingState } from '@/components/market/instrument';
import { useClock } from '@/lib/hooks/use-clock';
import { PeriodFields, SpanText } from '@/components/market/period';
import { StopTask, TaskState } from '@/components/market/tasks';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { Notice, Failure } from '@/components/feedback';
import { Results } from './results';

interface Props {
  item: MarketInstrument;
  feed: string | null;
  range?: MarketSpan;
  series: MarketSummary[];
  jobs: MarketJob[];
}
export function Series({ item, feed: requested, range, series, jobs }: Props) {
  const ui = useLocale();
  const { t } = ui;
  const valid = !requested || item.feeds.includes(requested);
  const feed = valid && requested ? requested : item.feeds[0];
  const market = { key: item.key, feed };
  const entry = series.find((s) => sameSeries(s, market));
  const initial = valid && range ? { ...market, ...range } : undefined;
  const active = jobs.filter((j) => !j.finished && sameSeries(j.window, market));
  const now = useClock();
  return (
    <>
      <section className="sheet inset stack">
        <div className="between">
          <div className="stack-sm">
            <h2>
              <Link href={marketHref(item.key)}>{item.key}</Link>
            </h2>
            <div className="cluster">
              <ListingState item={item} now={now} />
              <MarketModel item={item} />
            </div>
          </div>
          <SelectField
            label={t('Feed')}
            value={feed}
            onChange={(e) =>
              window.history.replaceState(
                null,
                '',
                archiveHref({ key: item.key, feed: e.target.value }),
              )
            }
          >
            {item.feeds.map((f) => (
              <option key={f} value={f}>
                {feedName(f, ui)}
              </option>
            ))}
          </SelectField>
        </div>
        {!valid && (
          <Notice tone="warning">
            {t('This feed is unavailable for the selected instrument. Choose another feed.')}
          </Notice>
        )}
        {isStream(feed) && (
          <Recorder
            item={item}
            feed={feed}
            live={activeListing(item, now)}
            current={active.find((j) => j.kind === 'record')}
          />
        )}
        <Range
          item={item}
          available={entry && seriesRange(entry)}
          feed={feed}
          initial={initial}
          latest={jobs.find((j) => j.kind === 'history' && sameSeries(j.window, market))}
          downloading={active.some((j) => j.kind === 'history')}
        />
      </section>
      {initial && <Results item={item} window={initial} collecting={active.length > 0} />}
    </>
  );
}

function Recorder({
  item,
  feed,
  live,
  current,
}: {
  item: MarketInstrument;
  feed: string;
  live: boolean;
  current?: MarketJob;
}) {
  const ui = useLocale();
  const { t, date } = ui;
  const [review, show] = useState(false);
  const blocked = useLaunchBlocked('record', { key: item.key, feed });
  const capture = useCaptureMutation();
  return (
    <div className="between">
      <div>
        <h3>{t('Continuous recording')}</h3>
        {current ? (
          <div className="cluster">
            <TaskState state={current.state} />
            <span className="hint">
              {current.latest ? date(current.latest.time) : t('Waiting for the first trade.')}
            </span>
          </div>
        ) : (
          <p className="hint">
            {t(
              live
                ? 'Records public trades even when this page is closed.'
                : 'This listing is not open for recording.',
            )}
          </p>
        )}
      </div>
      {current ? (
        <StopTask key={current.id} task={current} />
      ) : (
        <Button disabled={!live || blocked} variant="outline" onClick={() => show(true)}>
          {t('Start recording')}
        </Button>
      )}
      {review && (
        <ConfirmDialog
          title={t('Start recording')}
          destructive={false}
          summary={item.key}
          onClose={() => show(false)}
          blocked={
            current || !live ? t('Check the listing and running tasks before starting.') : undefined
          }
          action={t('Start recording')}
          onLateSuccess={retainTask}
          onSuccess={(job) => {
            show(false);
            acknowledgeTask(job);
          }}
          onConfirm={(beforeSend) =>
            capture.mutateAsync({ kind: 'record', payload: { key: item.key, feed }, beforeSend })
          }
        >
          <p>{feedName(feed, ui)}</p>
          <p>
            {t(
              'The gateway keeps writing trades to local storage after you leave this page. Stop it in Active tasks. A gateway restart ends the recording.',
            )}
          </p>
        </ConfirmDialog>
      )}
    </div>
  );
}

function Range({
  item,
  feed,
  available,
  initial,
  downloading,
  latest,
}: {
  item: MarketInstrument;
  feed: string;
  available?: MarketSpan;
  initial?: MarketWindow;
  downloading: boolean;
  latest?: MarketJob;
}) {
  const client = useQueryClient();
  const ui = useLocale();
  const { t } = ui;
  const [draft, setDraft] = useState(() =>
    asPeriod(
      initial ??
        (feed === 'delivery' && item.expires
          ? { from: item.expires, to: item.expires + 1 }
          : (available ?? recentRange(1, Date.now(), item.expires))),
    ),
  );
  const [include, check] = useState(true);
  const [submitted, setSubmitted] = useState(false);
  const [review, show] = useState<MarketWindow[]>();
  const [failures, report] = useState<{ feed: string; error: unknown }[]>([]);
  const capture = useCaptureMutation();
  const { span, errors } = readPeriod(draft, feed);
  const form = useRef<HTMLFormElement>(null);
  const selected = span && { key: item.key, feed, ...span };
  const refs = selected ? references(item, selected) : [];
  const blocked = useLaunchBlocked('history', { key: item.key, feed }, ...(include ? refs : []));
  const hasExpiry = feed === 'delivery' && !!item.expires;
  const cannotFetch = hasExpiry && span && !(span.from <= item.expires! && span.to > item.expires!);
  const same = initial && span && span.from === initial.from && span.to === initial.to;
  function submit(collect: boolean) {
    setSubmitted(true);
    if (!selected) {
      focusInvalid(form.current!);
      return;
    }
    if (collect) {
      if (blocked) return;
      show(include ? [selected, ...refs] : [selected]);
      return;
    }
    if (same) {
      void client.invalidateQueries({ queryKey: queryKeys.archivePages() });
      return;
    }
    window.history.pushState(null, '', archiveHref(selected));
  }
  return (
    <form
      ref={form}
      onSubmit={(e) => {
        e.preventDefault();
        submit(false);
      }}
      className="stack"
      noValidate
    >
      {submitted && <FormError errors={errors} />}
      <PeriodFields
        value={draft}
        feed={feed}
        onChange={setDraft}
        errors={submitted ? errors : {}}
        available={available}
        expiry={item.expires}
      />
      {cannotFetch && (
        <Notice tone="warning">
          {t('Include the expiration instant to retrieve settlement.')}
        </Notice>
      )}
      {refs.length > 0 && (
        <CheckField
          label={t('Include reference data for simulation: {feeds}', {
            feeds: refs.map((r) => feedName(r.feed, ui)).join(' · '),
          })}
          checked={include}
          onChange={(e) => check(e.target.checked)}
        />
      )}
      <div className="cluster">
        <Button type="submit">{t(same ? 'Read again' : 'Read local data')}</Button>
        <Button
          variant="outline"
          disabled={blocked || downloading || !!cannotFetch || capture.isPending}
          onClick={() => submit(true)}
        >
          {t(downloading ? 'Downloading…' : 'Fetch missing data')}
        </Button>
        {item.model !== 'quotes' && selected && isSignal(feed) && (
          <Link href={simulationHref('backtest', selected)}>{t('Backtest this range')}</Link>
        )}
      </div>
      {latest && (
        <div className="cluster">
          <span className="hint">{t('Last download')}</span>
          <SpanText span={latest.window} />
          <TaskState state={latest.state} />
          <span>{t('Saved: {count}', { count: latest.written })}</span>
          <Link href={archiveHref(latest.window)}>{t('Inspect range')}</Link>
          {latest.message && <p className="warning">{ui.problem(latest.message)}</p>}
        </div>
      )}
      {failures.map((f) => (
        <Failure
          key={f.feed}
          title={t('Could not start: {name}', { name: feedName(f.feed, ui) })}
          error={f.error}
          write
        />
      ))}
      {review && (
        <ConfirmDialog
          title={t('Download public history')}
          summary={item.key}
          onClose={() => show(undefined)}
          destructive={false}
          action={t('Start download')}
          onConfirm={async (beforeSend) => {
            const responses = await Promise.allSettled(
              review.map((payload) =>
                capture.mutateAsync({ kind: 'history', payload, beforeSend }),
              ),
            );
            const bad = responses.flatMap((r, n) =>
              r.status === 'rejected' ? [{ feed: review[n].feed, error: r.reason }] : [],
            );
            if (bad.length === review.length && bad.length === 1) throw bad[0].error;
            return {
              started: responses.flatMap((r) => (r.status === 'fulfilled' ? [r.value] : [])),
              failures: bad.filter((f) => !(f.error instanceof MissingTaskReceipt)),
            };
          }}
          onLateSuccess={({ started }) => started.forEach(retainTask)}
          onSuccess={({ started, failures }) => {
            report(failures);
            show(undefined);
            started.forEach(acknowledgeTask);
          }}
        >
          <p>
            {t(
              'Only unverified time ranges are requested. Check the task result and read local data again to see any remaining gaps.',
            )}
          </p>
          {review.map((row) => (
            <div key={row.feed} className="stack-sm">
              <strong>{feedName(row.feed, ui)}</strong>
              <SpanText span={row} />
            </div>
          ))}
        </ConfirmDialog>
      )}
    </form>
  );
}
