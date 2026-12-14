'use client';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useSearchParams } from 'next/navigation';
import { HardDrive } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { useLocale } from '@/components/providers/locale-provider';
import { MarketTable } from '@/components/market/catalog';
import { marketHref } from '@/lib/markets';
import { InstrumentDetails } from './instrument-details';

export function Markets() {
  const params = useSearchParams();
  const key = params.get('instrument');
  const { t } = useLocale();
  return (
    <div className="page-main">
      <div className="stack-sm">
        <div className="between">
          <h1>{t('Market data')}</h1>
          <Button variant="outline" asChild>
            <Link href="/markets/archive">
              <HardDrive aria-hidden />
              {t('Local archive')}
            </Link>
          </Button>
        </div>
        <p className="measure muted">
          {t(
            'Compare public markets and save data locally. A listing does not confirm permission to trade.',
          )}
        </p>
      </div>
      <MarketTable onChoose={(i) => window.history.replaceState(null, '', marketHref(i.key))} />
      {key && (
        <InstrumentDetails
          key={key}
          market={key}
          close={() => window.history.replaceState(null, '', '/markets')}
        />
      )}
    </div>
  );
}
