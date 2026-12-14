'use client';
import { useLocale } from '@/components/providers/locale-provider';

import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useState } from 'react';
import { queryKeys } from '@/lib/hooks/query-keys';
import { useSnapshotStale } from '@/lib/hooks/use-clock';
import { useStrategyModuleUsageQuery } from '@/lib/hooks/use-strategies';
import { instanceHref, originOrdersHref, resourceLabel } from '@/lib/display';
import { CheckField } from '@/components/fields';
import { CopyButton, Digest, Empty, QueryNotice, Refresh, Timestamp } from '@/components/feedback';
import { Facts, Records } from '@/components/records';
import { Pagination } from '@/components/pagination';
import { Modal } from '@/components/modal';
import { InstanceState, TradingMode } from '@/components/states';

const usageAge = 60_000;

export function Usage({ selector, close }: { selector: string; close: () => void }) {
  const { t, amount } = useLocale();

  const [filters, setFilters] = useState({ limit: 25, offset: 0, includeStopped: false });
  const query = useStrategyModuleUsageQuery(selector, filters, true);
  const data = query.data;
  const previous = useSnapshotStale(
    query,
    usageAge,
    queryKeys.strategyModuleUsage(selector, filters),
  );
  return (
    <Modal title={t('Revision usage')} size="wide" onClose={close}>
      <div className="between">
        <code>{selector}</code>
        <Refresh
          queries={[query]}
          label={t('Refresh usage')}
          maxAge={usageAge}
          unverified={previous}
        />
      </div>
      <CheckField
        checked={filters.includeStopped}
        onChange={(event) =>
          setFilters({ ...filters, offset: 0, includeStopped: event.target.checked })
        }
        label={t('Include stopped instances')}
      />
      <QueryNotice query={query} label={t('Revision usage')} />
      {data && (
        <>
          {previous && (
            <p className="warning" role="status">
              {t('Last check only')} · <Timestamp value={query.dataUpdatedAt} />
            </p>
          )}
          <Facts
            rows={[
              [t('Revision'), <Digest value={data.hash} key="hash" full />],
              [t('Running now'), previous ? t('Unknown') : amount(data.usage.count)],
              [
                filters.includeStopped ? t('All registered') : t('Matching instances'),
                previous ? t('Unknown') : amount(data.total),
              ],
              [t('First used'), <Timestamp key="first" value={data.usage.firstSeen} />],
              [t('Last change'), <Timestamp key="last" value={data.usage.lastSeen} />],
            ]}
          />
        </>
      )}
      <Pagination
        label={t('Instances pinned to this revision')}
        result={data}
        offset={filters.offset}
        limit={filters.limit}
        onChange={(offset, limit) => setFilters({ ...filters, offset, limit })}
      >
        {data && (
          <Records
            label={t('Instances pinned to this revision')}
            identify={(item) => item.id}
            items={data.instances}
            empty={
              <Empty
                title={t(previous ? 'Instance status not verified.' : 'No matching instances')}
              >
                <p>{t('Stopped instances also block revision deletion.')}</p>
              </Empty>
            }
            columns={[
              {
                title: t('Instance'),
                cell: (item) => (
                  <span className="cluster">
                    <Link href={instanceHref(item.id)}>{resourceLabel(item.id)}</Link>
                    <CopyButton display="icon" value={item.id} label={t('Copy instance ID')} />
                    {previous && (
                      <Link
                        className="inline-flex min-h-12 items-center"
                        href={originOrdersHref(item.originId)}
                      >
                        {t('Orders from this definition')}
                      </Link>
                    )}
                  </span>
                ),
              },
              {
                title: t('State'),
                cell: (item) => (
                  <InstanceState
                    running={previous ? undefined : item.running}
                    pendingStop={item.pendingStop}
                  />
                ),
              },
              {
                title: t('Order mode'),
                cell: (item) => <TradingMode dryRun={previous ? undefined : item.dryRun} />,
              },
              { title: t('Selector'), cell: (item) => <code>{item.strategySelector}</code> },
              { title: t('Providers'), cell: (item) => item.providers.join(', ') },
            ]}
          />
        )}
      </Pagination>
    </Modal>
  );
}
