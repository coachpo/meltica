'use client';
import { Digest, Notice } from '@/components/feedback';
import { useLocale } from '@/components/providers/locale-provider';
import type { InstanceSummary, StrategyModuleSummary } from '@/lib/types';
import { AliasList, RevisionInfo } from './catalog-delta';
import { PinImpact } from './refresh';

export function RemovalImpact({
  item,
  hash,
  followers,
}: {
  item: StrategyModuleSummary;
  hash?: string;
  followers: InstanceSummary[];
}) {
  const { t } = useLocale();
  const revisions = item.revisions.filter((rev) => !hash || rev.hash === hash);
  const replacing = hash === item.tagAliases.latest;
  const next = replacing
    ? item.revisions.find((rev) => rev.hash === item.latestReplacementHash)
    : undefined;
  const title = t('On the next matching refresh');
  return (
    <>
      <p>
        {hash
          ? t('The gateway will delete this source and its aliases.')
          : t('All revisions, aliases and source files for this strategy will be deleted.')}
      </p>
      <ul className="divide">
        {revisions.map((revision) => (
          <li key={revision.hash} className="stack-sm py-2">
            <div className="cluster">
              <RevisionInfo revision={revision} full />
            </div>
            <Digest value={revision.hash} full />
            <AliasList
              label={t('Current aliases')}
              tags={Object.keys(item.tagAliases).filter(
                (tag) => item.tagAliases[tag] === revision.hash,
              )}
            />
          </li>
        ))}
      </ul>
      {next ? (
        <Notice tone="warning" title={t('New latest')}>
          <div className="cluster">
            <RevisionInfo revision={next} full />
          </div>
          <Digest value={next.hash} full />
        </Notice>
      ) : (
        hash && !replacing && <p>{t('latest unchanged')}</p>
      )}
      {!!followers.length && (
        <section role="group" aria-label={title} className="stack-sm">
          <strong>{title}</strong>
          <p>
            {t(
              'Deletion leaves these instances on their current pins. If the aliases stay as shown, the next refresh will use these targets.',
            )}
          </p>
          <PinImpact
            items={followers}
            resolve={({ strategySelector: selector }) =>
              selector === item.name || selector === item.name + ':latest' ? next : undefined
            }
          />
        </section>
      )}
    </>
  );
}
