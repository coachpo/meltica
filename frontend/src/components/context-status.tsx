'use client';

import { resourceLabel } from '@/lib/display';
import type { ContextStatus } from '@/lib/types';
import { createContext, useContext, type ReactNode } from 'react';
import { useContextStatusQuery } from '@/lib/hooks/use-context';
import { useLocale } from './providers/locale-provider';
import { Notice } from './feedback';
import { Button } from './ui/button';

const Unverified = createContext<ContextStatus | undefined>(undefined);

export function useContextHold() {
  return useContext(Unverified);
}

export function ContextAvailability({ children }: { children: ReactNode }) {
  const { t } = useLocale();
  const status = useContextStatusQuery();
  const uncertain = status.data?.contextState === 'ready' ? undefined : status.data;
  const single = uncertain?.contextState === 'change_unverified';
  return (
    <Unverified.Provider value={uncertain}>
      {uncertain && (
        <div className="mb-4">
          <Notice
            tone="danger"
            title={t(single ? 'Configuration write unverified' : 'Restore outcome unverified')}
            announce
          >
            <p>
              {t(
                single
                  ? 'Configuration changes and transfers are paused. Other sessions can still run and receive account updates. You can stop them manually.'
                  : 'Dynamic connections and instances are stopped. The settings shown may differ from the database. Configuration changes and new transfers are blocked.',
              )}
            </p>
            {!!uncertain.uncertainInstances?.length && (
              <p>
                {t('Affected instances: {names}', {
                  names: uncertain.uncertainInstances.map(resourceLabel).join(', '),
                })}
              </p>
            )}
            {!!uncertain.uncertainProviders?.length && (
              <p>
                {t('Affected connections: {names}', {
                  names: uncertain.uncertainProviders.map(resourceLabel).join(', '),
                })}
              </p>
            )}
            <p>
              {t(
                single
                  ? 'Check the database before restarting the gateway. Do not repeat this change.'
                  : 'Do not retry the restore. Verify the database before restarting the gateway.',
              )}
            </p>
            <div className="cluster">
              <Button
                variant="outline"
                disabled={status.isFetching}
                onClick={() => void status.refetch()}
              >
                {status.isFetching ? t('Checking…') : t('Check gateway again')}
              </Button>
              {(status.isError || status.fetchStatus === 'paused') && (
                <span>{t('Cannot verify the latest gateway state.')}</span>
              )}
            </div>
          </Notice>
        </div>
      )}
      {children}
    </Unverified.Provider>
  );
}
