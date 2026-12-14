'use client';
import { GitBranch, FileCode } from 'lucide-react';
import type { StrategyOrigin } from '@/lib/types';
import { useLocale } from './providers/locale-provider';
import { shortHash, resourceLabel } from '@/lib/display';
import { Digest } from './feedback';

export function SourceOrigin({
  origin,
  contract,
  compact = false,
}: {
  origin: StrategyOrigin;
  contract: number;
  compact?: boolean;
}) {
  const { t } = useLocale();
  const tag = t('Contract {version}', { version: contract });
  if (origin.kind === 'local')
    return (
      <span className="cluster hint">
        <FileCode aria-hidden />
        {t('Local upload')} · {tag}
      </span>
    );
  if (compact)
    return (
      <span className="cluster hint">
        <GitBranch aria-hidden />
        <bdi>{resourceLabel(origin.name)}</bdi>
        <code title={origin.commit}>{shortHash(origin.commit)}</code>
      </span>
    );
  return (
    <div className="stack-sm">
      <div className="cluster">
        <GitBranch aria-hidden />
        <strong>
          <bdi>{resourceLabel(origin.name)}</bdi>
        </strong>
        <span className="hint">{tag}</span>
      </div>
      {origin.repositoryUrl && <code>{origin.repositoryUrl}</code>}
      <div className="cluster">
        <code>{origin.ref}</code>
        <span className="label">{t('Commit')}</span>
        <Digest full value={origin.commit} />
      </div>
    </div>
  );
}
