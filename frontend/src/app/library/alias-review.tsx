'use client';
import { useLocale } from '@/components/providers/locale-provider';
import { Digest } from '@/components/feedback';
import { InstanceState, TradingMode } from '@/components/states';
import { Records } from '@/components/records';
import type { SourceAliasChange, SourceImpact } from '@/lib/types';
import { resourceLabel } from '@/lib/display';

export function AliasReview({
  aliases,
  kept,
  affected,
}: {
  aliases: SourceAliasChange[];
  kept?: SourceAliasChange[];
  affected: SourceImpact[];
}) {
  const { t } = useLocale();
  return (
    <>
      <section className="stack-sm">
        <h3>{t('Alias changes')}</h3>
        {aliases.length ? (
          <Records
            dense
            label={t('Alias changes')}
            items={aliases}
            identify={(a) => a.name + ':' + a.tag}
            columns={[
              {
                title: t('Current alias'),
                cell: (a) => <code>{resourceLabel(a.name + ':' + a.tag)}</code>,
              },
              {
                title: t('Current'),
                cell: (a) =>
                  a.previous ? (
                    <Digest value={a.previous} />
                  ) : (
                    <span className="hint">{t('Unassigned')}</span>
                  ),
              },
              { title: t('Proposed'), cell: (a) => <Digest value={a.hash} /> },
            ]}
          />
        ) : (
          <p className="hint">{t('No alias changes')}</p>
        )}
        {!!kept?.length && (
          <div className="stack-sm">
            <strong>{t('Unchanged aliases')}</strong>
            {kept.map((a) => (
              <div key={a.name + ':' + a.tag} className="between">
                <code>{resourceLabel(a.name + ':' + a.tag)}</code>
                {a.previous && <Digest value={a.previous} />}
              </div>
            ))}
          </div>
        )}
      </section>
      {affected.length ? (
        <section className="stack-sm">
          <h3>{t('Refresh impact')}</h3>
          <p>
            {t(
              'Instance pins change only on a separate refresh. Running instances can restart then.',
            )}
          </p>
          <Records
            label={t('Refresh impact')}
            items={affected}
            identify={(i) => i.originId}
            columns={[
              {
                title: t('Instance'),
                cell: (i) => (
                  <>
                    <bdi>{resourceLabel(i.id)}</bdi>
                    <code className="block hint">{resourceLabel(i.selector)}</code>
                  </>
                ),
              },
              {
                title: t('Status'),
                cell: (i) => (
                  <div className="stack-sm">
                    <InstanceState running={i.running} />
                    <TradingMode dryRun={i.dryRun} />
                  </div>
                ),
              },
              { title: t('Current'), cell: (i) => <Digest value={i.hash} /> },
              {
                title: t('Proposed'),
                cell: (i) =>
                  i.hash === i.nextHash ? (
                    <span>{t('Keeps the current pin')}</span>
                  ) : (
                    <Digest value={i.nextHash} />
                  ),
              },
            ]}
          />
        </section>
      ) : (
        <p className="hint">{t('No instance would follow these changes.')}</p>
      )}
    </>
  );
}
