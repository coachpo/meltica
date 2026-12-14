'use client';
import { useState } from 'react';
import { useSearchParams } from 'next/navigation';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import dynamic from 'next/dynamic';
import { FlaskConical, Radio, Search } from 'lucide-react';
import { useLocale } from '@/components/providers/locale-provider';
import { useSimulationIndexQuery } from '@/lib/hooks/use-simulations';
import { feedName } from '@/lib/markets';
import { shortHash, resourceLabel } from '@/lib/display';
import type { SimulationIndex, SimulationSearch } from '@/lib/types';
import { readSelection, runStates, runHistoryHref } from './search';
import { TaskReceipts } from '@/components/market/launch-recovery';
import { TaskState } from '@/components/market/tasks';
import { Button } from '@/components/ui/button';
import { Heading, Empty, Refresh, QueryNotice, Timestamp, Loading } from '@/components/feedback';
import { Field, SelectField } from '@/components/fields';
import { Records } from '@/components/records';
import { Pagination } from '@/components/pagination';

const Report = dynamic(() => import('./report').then((x) => x.Report), {
  loading: () => <Loading label="Simulation report" />,
});
const Composer = dynamic(() => import('./composer').then((x) => x.Composer), {
  loading: () => <Loading label="Simulation setup" />,
});
function Runs({
  page,
  search,
  pending,
  change,
}: {
  page: SimulationIndex;
  pending: boolean;
  search: SimulationSearch;
  change: (next: SimulationSearch) => void;
}) {
  const ui = useLocale();
  const { t, amount } = ui;
  return (
    <Records
      items={page.runs}
      identify={(i) => i.id}
      label={t('Run history')}
      remoteSort={{
        pending,
        field: search.sort,
        descending: search.direction === 'desc',
        change: (sort: SimulationSearch['sort'], descending) =>
          change({
            sort,
            direction: sort ? (descending ? 'desc' : 'asc') : undefined,
            offset: 0,
          }),
      }}
      empty={<Empty title={t('No matching runs.')} />}
      columns={[
        {
          title: t('Run'),
          width: '28%',
          cell: (h) => (
            <>
              <Link href={runHistoryHref(search, h.id)}>
                {h.key}
                <span className="sr-only">
                  {' '}
                  · {t('Run ID')}: {h.id}
                </span>
              </Link>
              <span className="hint block">
                {t(h.mode === 'paper' ? 'Paper session' : 'Backtest')} · {feedName(h.feed, ui)}
              </span>
              <code>{h.id.slice(0, 8)}</code>
            </>
          ),
          sort: 'market',
        },
        {
          title: t('Strategy'),
          width: '15%',
          cell: (h) => (
            <>
              {resourceLabel(h.strategy)}
              <span className="hint block">
                {resourceLabel(h.tag)} · <code>{shortHash(h.hash)}</code>
              </span>
            </>
          ),
          sort: 'strategy',
        },
        { title: t('State'), cell: (h) => <TaskState state={h.state} /> },
        {
          title: t('Fills'),
          width: '9%',
          numeric: true,
          cell: (h) => amount(h.fills),
          sort: 'fills',
        },
        {
          title: t('Net P&L'),
          numeric: true,
          cell: (h) =>
            h.observations ? (
              <>
                <span title={amount(h.pnl)}>{ui.summary(h.pnl, 12)}</span>{' '}
                <span className="hint block">{h.currency}</span>
              </>
            ) : (
              t('Not reported')
            ),
        },
        {
          title: t('Started'),
          width: '19%',
          cell: (h) => <Timestamp value={h.started} />,
          sort: 'started',
        },
      ]}
    />
  );
}

function Index({ search }: { search: SimulationSearch }) {
  const { t, label } = useLocale();
  const [input, setInput] = useState<{ value: string; base?: string }>();
  const draft = (input && input.base === search.q ? input.value : search.q) ?? '';
  const edit = (value: string) => setInput({ value, base: search.q });
  const query = useSimulationIndexQuery(search);
  const displayed = query.data?.search ?? search;
  const filtered = !!(search.q || search.mode || search.state);
  const empty =
    !filtered && !draft && !search.offset && query.data?.total === 0 && !query.isPlaceholderData;
  function change(next: SimulationSearch) {
    window.history.replaceState(null, '', runHistoryHref({ ...search, ...next }));
  }
  function apply(next: SimulationSearch) {
    change({ q: draft.trim() || undefined, offset: 0, ...next });
  }
  return (
    <div className="page-main">
      <Heading
        title={t('Simulations')}
        subtitle={t('Use archived or live public data. Orders stay in the local sandbox.')}
      >
        <Refresh queries={[query]} maxAge={20000} />
        <Button asChild variant="outline">
          <Link href="/lab?mode=paper">
            <Radio aria-hidden />
            {t('New paper session')}
          </Link>
        </Button>
        <Button asChild>
          <Link href="/lab?mode=backtest">
            <FlaskConical aria-hidden />
            {t('New backtest')}
          </Link>
        </Button>
      </Heading>
      <TaskReceipts group="lab" />
      <section className="sheet">
        <div className="stack inset">
          <div className="between">
            <h2>{t('Run history')}</h2>
            {query.isPlaceholderData && (
              <p className="hint" role="status">
                {t('Updating results. The previous page is still visible.')}
              </p>
            )}
            {!!query.data?.active && !query.isPlaceholderData && (
              <span className="hint">{t('{count} active', { count: query.data.active })}</span>
            )}
          </div>
          {!empty && (
            <form
              className="stack-sm"
              onSubmit={(event) => {
                event.preventDefault();
                apply({});
              }}
            >
              <div className="filter-row">
                <Field
                  type="search"
                  label={t('Instrument, strategy, tag, hash or run ID')}
                  value={draft}
                  onChange={(e) => edit(e.target.value)}
                />
                <SelectField
                  label={t('Source')}
                  value={search.mode ?? ''}
                  onChange={(e) =>
                    apply({ mode: (e.target.value as SimulationSearch['mode']) || undefined })
                  }
                >
                  <option value="">{t('All sources')}</option>
                  <option value="backtest">{t('Backtest')}</option>
                  <option value="paper">{t('Paper session')}</option>
                </SelectField>
                <SelectField
                  label={t('State')}
                  value={search.state ?? ''}
                  onChange={(e) =>
                    apply({ state: (e.target.value as SimulationSearch['state']) || undefined })
                  }
                >
                  <option value="">{t('All states')}</option>
                  {runStates.map((value) => (
                    <option key={value} value={value}>
                      {value === 'active' ? t('All active runs') : label(value)}
                    </option>
                  ))}
                </SelectField>
                <Button type="submit" variant="outline">
                  <Search aria-hidden />
                  {t('Search')}
                </Button>
              </div>
              {filtered && (
                <div className="cluster">
                  {search.q && <code>{search.q}</code>}
                  <Button
                    variant="link"
                    onClick={() => {
                      edit('');
                      apply({ q: undefined, mode: undefined, state: undefined });
                    }}
                  >
                    {t('Clear filters')}
                  </Button>
                </div>
              )}
            </form>
          )}
          <QueryNotice query={query} label={t('Run history')} />
        </div>
        {empty ? (
          <Empty title={t('No simulations yet.')}>
            <p>
              {t(
                'Use live public trades for a paper session or save a historical range for a backtest. No exchange credentials are needed.',
              )}
            </p>
            <div className="cluster">
              <Link href="/markets">{t('Find an instrument')}</Link>
              <Link href="/markets/archive">{t('Local archive')}</Link>
            </div>
          </Empty>
        ) : (
          <div aria-busy={query.isPlaceholderData}>
            <Pagination
              label={t('Run history')}
              result={query.data}
              pending={query.isPlaceholderData}
              showRange
              offset={displayed.offset ?? 0}
              limit={displayed.limit ?? 10}
              onChange={(offset, limit) => change({ offset, limit })}
            >
              {query.data && (
                <Runs
                  page={query.data}
                  search={displayed}
                  change={change}
                  pending={query.isPlaceholderData}
                />
              )}
            </Pagination>
          </div>
        )}
      </section>
    </div>
  );
}

export function Lab() {
  const params = useSearchParams();
  const mode = params.get('mode');
  const id = params.get('run');
  const selection = readSelection(params);
  if (id) return <Report key={id} id={id} back={runHistoryHref(selection)} />;
  if (mode === 'paper' || mode === 'backtest')
    return (
      <Composer
        key={JSON.stringify([mode, params.get('key'), params.get('from'), params.get('to')])}
        mode={mode}
      />
    );
  return <Index search={selection} />;
}
