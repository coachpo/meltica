'use client';
import { useEffect, useRef } from 'react';
import { IncompleteRefresh } from '@/lib/api/refresh-receipt';
import { instanceHref, resourceLabel } from '@/lib/display';
import type { RefreshEffects } from '@/lib/types';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useLocale } from '@/components/providers/locale-provider';
import { Digest, Notice } from '@/components/feedback';

export const resultLabels = {
  refreshed: 'Pin updated',
  alreadyPinned: 'Pin unchanged',
  retired: 'Missing selector, stopped',
  unmatched: 'No matching instance',
} as const;

const issueLabels = {
  resolve: 'Check the selector',
  stop: 'Check the stop and restart state',
  configuration: 'Check settings',
  replace: 'Check the current pin and running state',
} as const;

export function refreshFailure(error: unknown) {
  return error instanceof IncompleteRefresh ? <Outcome effects={error.effects} /> : null;
}

function Outcome({ effects }: { effects: RefreshEffects }) {
  const { t } = useLocale();
  const region = useRef<HTMLElement>(null);
  useEffect(() => {
    region.current?.focus();
  }, []);
  return (
    <section
      role="region"
      aria-label={t('Refresh outcome')}
      tabIndex={-1}
      ref={region}
      className="stack"
    >
      <Notice
        title={t(effects.tagAssigned ? 'Tag assigned. Catalog reloaded.' : 'Catalog reloaded.')}
        tone="warning"
      >
        <p>
          {t(
            'Some instances could not be refreshed. Check their current state before a new review.',
          )}
        </p>
      </Notice>
      <ul className="divide">
        {effects.issues.map((issue) => (
          <li key={issue.instance} className="py-2 stack-sm">
            <div className="cluster">
              <Link href={instanceHref(issue.instance)}>{resourceLabel(issue.instance)}</Link>
              <code>{resourceLabel(issue.selector)}</code>
            </div>
            <div>
              {t(issueLabels[issue.stage])}
              {issue.setting && (
                <>
                  {' '}
                  · <code>{resourceLabel(issue.setting)}</code>
                </>
              )}
            </div>
            <span className="hint">{t('Previous hash')}</span>
            <Digest full value={issue.previousHash} />
          </li>
        ))}
      </ul>
      {effects.results.length > 0 && (
        <div className="stack-sm">
          <strong>{t('Confirmed results')}</strong>
          <ul className="divide">
            {effects.results.map((item) => (
              <li
                key={item.reason === 'unmatched' ? 's:' + item.selector : 'i:' + item.instances[0]}
                className="py-2 stack-sm"
              >
                <div className="cluster">
                  {item.reason !== 'unmatched' && (
                    <Link href={instanceHref(item.instances[0])}>
                      {resourceLabel(item.instances[0])}
                    </Link>
                  )}
                  <code>{resourceLabel(item.selector)}</code>
                  {t(resultLabels[item.reason])}
                </div>
                {item.reason !== 'unmatched' && <Digest value={item.hash} full />}
              </li>
            ))}
          </ul>
        </div>
      )}
    </section>
  );
}
