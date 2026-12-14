'use client';
import { useState } from 'react';
import { useRouter, useSearchParams } from 'next/navigation';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useLocale } from '@/components/providers/locale-provider';
import { useMarketQuery, useMarketInventoryQuery } from '@/lib/hooks/use-markets';
import { useStrategyModulesQuery, useStrategyModuleQuery } from '@/lib/hooks/use-strategies';
import { TaskReceipts } from '@/components/market/launch-recovery';
import { acknowledgeTask, useLaunchBlocked, retainTask } from '@/lib/hooks/use-task-receipts';
import { useLaunchSimulation } from '@/lib/hooks/use-simulations';
import { Heading, QueryProblem, QueryNotice, Notice, Digest, Empty } from '@/components/feedback';
import { Button } from '@/components/ui/button';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { FormError, SelectField, focusInvalid } from '@/components/fields';
import { MarketPicker } from '@/components/market/catalog';
import { ListingState, MarketModel, MarketObservation } from '@/components/market/instrument';
import { useClock } from '@/lib/hooks/use-clock';
import { PeriodFields, SpanText } from '@/components/market/period';
import { SourceOrigin } from '@/components/source-origin';
import { SettingsFields } from '@/components/settings-fields';
import { shortHash, resourceLabel } from '@/lib/display';
import {
  asPeriod,
  archiveHref,
  marketHref,
  simulationHref,
  runHref,
  feedName,
  activeListing,
  isSignal,
  isStream,
  readPeriod,
  recentRange,
  selectedRange,
  seriesRange,
  references,
  sameSeries,
} from '@/lib/markets';
import { readValues, initialValues, type Values } from '@/lib/configuration';
import { isSensitiveSettingKey } from '@/lib/settings';
import type {
  MarketInstrument,
  MarketSpan,
  MarketSummary,
  SimulationHeader,
  SimulationSubmission,
} from '@/lib/types';
import { ScenarioFields } from './scenario-fields';
import { parseScenario } from './scenario';

type Mode = SimulationHeader['mode'];
function Setup({
  item,
  mode,
  feed,
  period,
  local,
}: {
  item: MarketInstrument;
  mode: Mode;
  feed: string;
  period?: MarketSpan;
  local: MarketSummary[];
}) {
  const ui = useLocale();
  const { t, label } = ui;
  const router = useRouter();
  const venue = useClock();
  const params = useSearchParams();
  const paper = mode === 'paper';
  const entry = local.find((row) => sameSeries(row, { key: item.key, feed }));
  const available = entry && seriesRange(entry);
  const [draft, setDraft] = useState(() =>
    asPeriod(period ?? available ?? recentRange(1, Date.now(), item.expires)),
  );
  const [specify, edit] = useState<Values>({});
  const [inputs, setInputs] = useState<Values>({});
  const selector = params.get('strategy') ?? '';
  const [submitted, setSubmitted] = useState(false);
  const [review, confirm] = useState<{ item: MarketInstrument; payload: SimulationSubmission }>();
  const launch = useLaunchSimulation();
  const catalog = useStrategyModulesQuery();
  const detail = useStrategyModuleQuery(selector, !!selector);
  const meta = detail.data?.metadata;
  const schema =
    meta?.config.filter((f) => f.name !== 'dry_run' && !isSensitiveSettingKey(f.name)) ?? [];
  const values = { ...initialValues(schema), ...inputs };
  const strategy = readValues(schema, values);
  const scenario = parseScenario(item, specify);
  const times = readPeriod(draft, feed);
  const span = paper ? { from: 0, to: 0 } : times.span;
  const marketWindow = span ? { key: item.key, feed, ...span } : undefined;
  const deps = !paper && marketWindow ? references(item, marketWindow) : [];
  const problems: Values = {
    ...strategy.fields,
    ...scenario.errors,
    ...(paper ? {} : times.errors),
  };
  const invalidPin =
    !!selector &&
    !!catalog.data &&
    !catalog.data.modules.some((m) => m.revisions.some((r) => selector === m.name + '@' + r.hash));
  if (!selector) problems.strategy = 'Select a strategy revision.';
  else if (
    invalidPin ||
    (detail.data && selector !== detail.data.name + '@' + detail.data.selectedRevisionHash)
  )
    problems.strategy = 'Choose a listed revision hash.';
  else if (
    meta &&
    !meta.events?.some(
      (e) => e === 'Trade' || e === 'Ticker' || (feed === '1m' && e === 'KlineSummary'),
    )
  )
    problems.strategy = 'This revision has no handler for the selected feed.';
  else if (
    meta?.config.some((f) => f.required && (isSensitiveSettingKey(f.name) || f.name === 'dry_run'))
  )
    problems.strategy = 'Required private settings are not available in a sandbox.';
  if (!paper && item.expires && span && span.to > item.expires)
    problems.to = 'End must not be after expiry.';
  const unreconciled = useLaunchBlocked(mode, { key: item.key, feed });
  const unavailable = paper && !activeListing(item, venue);
  const blocked =
    unreconciled ||
    unavailable ||
    !meta ||
    catalog.error ||
    detail.error ||
    detail.fetchStatus === 'paused';
  return (
    <form
      className="stack-lg"
      noValidate
      onSubmit={(e) => {
        e.preventDefault();
        setSubmitted(true);
        if (!marketWindow || !detail.data || Object.keys(problems).length || blocked) {
          focusInvalid(e.currentTarget);
          return;
        }
        confirm({
          item,
          payload: {
            observedAt: item.observedAt,
            contract: detail.data.contract,
            window: marketWindow,
            selector,
            config: strategy.config,
            parameters: scenario.parameters,
            seed: scenario.seed,
          },
        });
      }}
    >
      {submitted && <FormError errors={problems} />}
      {!paper ? (
        <section className="sheet inset stack">
          <h2>{t('Data window')}</h2>
          <PeriodFields
            feed={feed}
            value={draft}
            onChange={setDraft}
            errors={submitted ? problems : {}}
            available={available}
            expiry={item.expires}
          />
          {available ? (
            <p className="hint">
              {t('Local bounds, not verified coverage')}: <SpanText span={available} />
            </p>
          ) : (
            <p className="hint">{t('No local range reported for this feed.')}</p>
          )}
          {deps.length > 0 && (
            <p>
              {t('Also required')}: {deps.map((d) => feedName(d.feed, ui)).join(' · ')}
            </p>
          )}
          <div>
            <Link href={archiveHref(marketWindow ?? { key: item.key, feed })}>
              {t('Check coverage or download missing events')}
            </Link>
          </div>
        </section>
      ) : (
        <Notice tone={unavailable ? 'warning' : 'info'}>
          {t(
            unavailable
              ? 'This listing is not open for recording.'
              : 'Paper trading uses public trades as they arrive. No private connection is needed. It continues on the gateway when you leave this page.',
          )}
        </Notice>
      )}
      <section className="sheet inset stack">
        <h2>{t('Strategy and inputs')}</h2>
        <QueryNotice query={catalog} label={t('Strategy library')} />
        {catalog.data && (
          <SelectField
            required
            label={t('Pinned strategy revision')}
            value={selector}
            error={submitted || invalidPin ? problems.strategy : undefined}
            onChange={(e) => {
              const next = new URLSearchParams(params);
              if (e.target.value) next.set('strategy', e.target.value);
              else next.delete('strategy');
              window.history.replaceState(null, '', '/lab?' + next);
              setInputs({});
            }}
          >
            <option value="">{t('Choose a revision')}</option>
            {catalog.data.modules.map((m) => (
              <optgroup label={resourceLabel(m.name)} key={m.name}>
                {m.revisions.map((r) => (
                  <option key={r.hash} value={m.name + '@' + r.hash}>
                    {resourceLabel(m.name)} · {r.tag ? resourceLabel(r.tag) + ' · ' : ''}
                    {shortHash(r.hash)}{' '}
                    {m.selectedRevisionHash === r.hash ? '(' + t('Latest') + ')' : ''}
                  </option>
                ))}
              </optgroup>
            ))}
          </SelectField>
        )}
        {selector && <QueryNotice query={detail} label={t('Strategy')} />}
        {meta && (
          <>
            <p>{label(meta.description ?? '')}</p>
            {detail.data && (
              <SourceOrigin origin={detail.data.origin} contract={detail.data.contract} />
            )}
            <SettingsFields
              schema={schema}
              values={values}
              errors={strategy.fields}
              submitted={submitted}
              change={(key, value) => setInputs({ ...inputs, [key]: value })}
            />
          </>
        )}
        <p className="hint">
          {t(
            'The script runs against the local matching engine. The dry run setting for gateway instances does not apply.',
          )}
        </p>
      </section>
      <div className="sheet inset stack-lg">
        <ScenarioFields
          mode={mode}
          item={item}
          scenario={scenario}
          submitted={submitted}
          change={(patch) => edit({ ...specify, ...patch })}
        />
      </div>
      <div className="cluster">
        <Button
          type="submit"
          disabled={unreconciled || unavailable || launch.isPending || (!!selector && !!blocked)}
        >
          {t('Review simulation')}
        </Button>
        <Button variant="outline" asChild>
          <Link href="/lab">{t('Cancel')}</Link>
        </Button>
      </div>
      {review && (
        <ConfirmDialog
          title={t(paper ? 'Start a paper session?' : 'Run a backtest?')}
          summary={item.key}
          destructive={false}
          blocked={
            review.payload.contract !== detail.data?.contract
              ? t('registered script uses a different contract')
              : review.payload.observedAt !== item.observedAt
                ? t('Instrument terms changed. Reload and review them again.')
                : unavailable
                  ? t('Check the listing and running tasks before starting.')
                  : undefined
          }
          action={t(paper ? 'Start paper session' : 'Run backtest')}
          onClose={() => confirm(undefined)}
          onConfirm={(beforeSend) =>
            launch.mutateAsync({ mode, payload: review.payload, beforeSend })
          }
          onLateSuccess={retainTask}
          onSuccess={(job) => {
            confirm(undefined);
            router.push(runHref(job.id));
            acknowledgeTask(job);
          }}
        >
          <p>
            {feedName(feed, ui)} · {t(paper ? 'Public stream' : 'Local archive')}
          </p>
          {!paper && <SpanText span={review.payload.window} />}
          <Digest value={review.payload.selector} full />
          <MarketObservation item={review.item} />
          <p>
            {t(
              'Simulated fills only. Public data does not reveal queue position. Estimates use the displayed fees, delays and volume limits.',
            )}
          </p>
          <details open>
            <summary>{t('Simulation inputs')}</summary>
            <pre>{JSON.stringify(review.payload, null, 2)}</pre>
          </details>
        </ConfirmDialog>
      )}
    </form>
  );
}

function Selection({ item, mode }: { item: MarketInstrument; mode: Mode }) {
  const params = useSearchParams();
  const ui = useLocale();
  const { t } = ui;
  const now = useClock();
  const inventory = useMarketInventoryQuery();
  const feeds = item.feeds.filter(mode === 'paper' ? isStream : isSignal);
  const requested = params.get('feed');
  const feed = feeds.find((f) => f === requested) ?? feeds[0];
  const range = selectedRange(params);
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
          {feed && (
            <SelectField
              label={t('Feed')}
              value={feed}
              onChange={(e) =>
                window.history.replaceState(
                  null,
                  '',
                  simulationHref(
                    mode,
                    { key: item.key, feed: e.target.value, ...range },
                    params.get('strategy'),
                  ),
                )
              }
            >
              {feeds.map((f) => (
                <option key={f} value={f}>
                  {feedName(f, ui)}
                </option>
              ))}
            </SelectField>
          )}
        </div>
      </section>
      {item.model === 'quotes' || !feed ? (
        <Notice tone="warning">
          <p>
            {t(
              'This product has no local execution model. Select another instrument to simulate orders.',
            )}
          </p>
          <Link href={archiveHref({ key: item.key })}>{t('Open archive')}</Link>
        </Notice>
      ) : requested && requested !== feed ? (
        <Notice tone="warning">
          <p>{t('This feed is unavailable for the selected instrument. Choose another feed.')}</p>
          <Link href={simulationHref(mode, { key: item.key, feed }, params.get('strategy'))}>
            {feedName(feed, ui)}
          </Link>
        </Notice>
      ) : mode === 'backtest' &&
        inventory.isPending &&
        !inventory.error &&
        inventory.fetchStatus !== 'paused' ? (
        <QueryNotice query={inventory} label={t('Saved data')} />
      ) : (
        <>
          {mode === 'backtest' && <QueryProblem query={inventory} label={t('Saved data')} />}
          <Setup
            item={item}
            mode={mode}
            feed={feed}
            local={inventory.data?.series ?? []}
            period={range}
          />
        </>
      )}
    </>
  );
}

export function Composer({ mode }: { mode: Mode }) {
  const { t } = useLocale();
  const params = useSearchParams();
  const key = params.get('key') ?? '';
  const [picker, show] = useState(false);
  const instrument = useMarketQuery(key);
  return (
    <div className="page-main">
      <Heading
        title={t(mode === 'paper' ? 'New paper session' : 'New backtest')}
        back={['/lab', t('Simulations')]}
        subtitle={t('Local matching only. No account credentials or exchange orders.')}
      >
        {key && (
          <Button variant="outline" onClick={() => show(true)}>
            {t('Change instrument')}
          </Button>
        )}
      </Heading>
      <TaskReceipts group="lab" />
      {!key ? (
        <section className="sheet inset stack">
          <Empty title={t('Choose a market to begin.')}>
            {params.get('strategy') && <code>{params.get('strategy')}</code>}
            <Button onClick={() => show(true)}>{t('Choose an instrument')}</Button>
            {mode === 'backtest' && (
              <Link href="/markets/archive">{t('Use a saved data range')}</Link>
            )}
          </Empty>
        </section>
      ) : (
        <QueryNotice query={instrument} label={t('Instrument')} />
      )}
      {instrument.data && <Selection item={instrument.data} mode={mode} />}
      {picker && (
        <MarketPicker
          description={
            key
              ? t(
                  'A different instrument keeps your strategy revision but resets the range, order size and simulation settings.',
                )
              : undefined
          }
          close={() => show(false)}
          onChoose={(item) => {
            if (item.key === key) return;
            window.history.replaceState(
              null,
              '',
              simulationHref(mode, { key: item.key }, params.get('strategy')),
            );
          }}
        />
      )}
    </div>
  );
}
