'use client';
import { useLocale } from '@/components/providers/locale-provider';
import { Digest } from '@/components/feedback';
import { resourceLabel, shortHash } from '@/lib/display';
import type { CatalogChange } from './revisions';

type Row = CatalogChange['revisions'][number];

export function RevisionInfo({
  revision,
  full,
}: {
  revision: NonNullable<Row['after']> | NonNullable<Row['before']>;
  full: boolean;
}) {
  const { t } = useLocale();
  const { tag, contract, origin } = revision;
  return (
    <>
      {tag && <code>{resourceLabel(tag)}</code>}
      <span>{t('Contract {version}', { version: contract })}</span>
      {full &&
        (origin.kind === 'git' ? (
          <span className="cluster hint">
            <bdi>{resourceLabel(origin.name)}</bdi>
            <code>{origin.ref}</code>
            <code>{origin.commit}</code>
          </span>
        ) : (
          <span className="hint">{t('Local upload')}</span>
        ))}
    </>
  );
}

export function AliasList({ tags, label }: { tags: string[]; label: string }) {
  if (!tags.length) return null;
  return (
    <div className="cluster">
      <span className="hint">{label}</span>
      {tags.map((tag) => (
        <code className="tag" key={tag}>
          {resourceLabel(tag)}
        </code>
      ))}
    </div>
  );
}

export function CatalogDelta({ change, full = false }: { change: CatalogChange; full?: boolean }) {
  const { t } = useLocale();
  const { active, hash, revisions } = change;
  return (
    <div className="stack-sm min-w-0">
      <div className="cluster">
        <strong>
          <bdi>{resourceLabel(change.name)}</bdi>
        </strong>
        {!hash ? (
          <span className="warning">{t('Removed from registry')}</span>
        ) : active === hash ? (
          <span>{t('latest unchanged')}</span>
        ) : (
          <>
            <span>
              {active ? t('Loaded {hash}', { hash: shortHash(active) }) : t('not loaded')}
            </span>
            <span>
              {t('Registry latest')} {shortHash(hash)}
            </span>
          </>
        )}
        {change.accessChanged && <span>{t('Source access changed')}</span>}
      </div>
      <ul className="stack-sm">
        {revisions.map((row) => {
          const revision = row.after ?? row.before!;
          return (
            <li key={row.hash} className="stack-sm">
              {row.modified && full && row.before && (
                <div className="cluster">
                  <span>{t('Current')}</span>
                  <RevisionInfo revision={row.before} full />
                </div>
              )}
              <div className="cluster">
                <span>
                  {t(
                    !row.after
                      ? 'Revision removed'
                      : !row.before
                        ? 'New revision'
                        : row.modified
                          ? 'Revision metadata changed'
                          : 'Alias changes',
                  )}
                </span>
                <RevisionInfo revision={revision} full={full} />
                {!full && <code>{shortHash(row.hash)}</code>}
              </div>
              {full && (
                <>
                  <Digest value={row.hash} full />
                  <AliasList tags={row.detached} label={t('Remove aliases')} />
                  <AliasList tags={row.assigned} label={t('Assign aliases')} />
                </>
              )}
            </li>
          );
        })}
      </ul>
    </div>
  );
}
