'use client';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import { useState } from 'react';
import { venueName, venues } from '@/lib/markets';
import { Modal } from '@/components/modal';
import { Button } from '@/components/ui/button';
import { Failure, QueryNotice } from '@/components/feedback';
import { SelectField } from '@/components/fields';
import { useLocale } from '@/components/providers/locale-provider';
import { useDiscoverMutation, useMarketFamiliesQuery } from '@/lib/hooks/use-markets';
import type { MarketScope } from '@/lib/types';

export function discoveryScope(filter: Partial<MarketScope>): MarketScope {
  const segment = filter.segment || 'SPOT';
  const venue =
    filter.venue || Object.entries(venues).find(([, ids]) => ids.some((id) => id === segment))![0];
  return { venue, segment, family: filter.family };
}

export function ScopeSelect({
  value,
  change,
  includeAll = false,
}: {
  value: Partial<MarketScope>;
  change: (value: MarketScope) => void;
  includeAll?: boolean;
}) {
  const { t } = useLocale();
  const venue = value.venue || '';
  const segments =
    venue === 'okx' || venue === 'binance'
      ? venues[venue]
      : Array.from(new Set(Object.values(venues).flat()));
  return (
    <>
      <SelectField
        label={t('Exchange')}
        value={venue}
        onChange={(e) => change({ venue: e.target.value, segment: includeAll ? '' : 'SPOT' })}
      >
        {includeAll && <option value="">{t('All exchanges')}</option>}
        {Object.keys(venues).map((id) => (
          <option key={id} value={id}>
            {venueName(id)}
          </option>
        ))}
      </SelectField>
      <SelectField
        label={t('API market')}
        value={value.segment ?? ''}
        onChange={(e) => change({ venue, segment: e.target.value })}
      >
        {includeAll && <option value="">{t('All markets')}</option>}
        {segments.map((id) => (
          <option key={id} value={id}>
            {id}
          </option>
        ))}
      </SelectField>
    </>
  );
}

export function Discovery({
  close,
  done,
  initial,
}: {
  initial: MarketScope;
  close: () => void;
  done: (scope: MarketScope) => void;
}) {
  const { t } = useLocale();
  const [scope, setScope] = useState(initial);
  const special = scope.venue === 'okx' && ['OPTION', 'EVENTS'].includes(scope.segment);
  const query = useMarketFamiliesQuery({ venue: scope.venue, segment: scope.segment }, special);
  const discover = useDiscoverMutation();
  const screen = useReviewScope();
  const busy = discover.isPending;
  const ready =
    !screen.left &&
    (!special || (!!scope.family && query.data?.families.includes(scope.family) && !query.error));
  return (
    <Modal
      title={t('Discover instruments')}
      size="compact"
      onClose={close}
      busy={busy}
      description={t(
        'Read public listings from one API market. Contracts no longer listed here keep their local history.',
      )}
      footer={
        <>
          <Button variant="outline" disabled={busy} onClick={close}>
            {t('Cancel')}
          </Button>
          <Button type="submit" form="discover-market" disabled={busy || !ready}>
            {t(busy ? 'Discovering…' : 'Update catalog')}
          </Button>
        </>
      }
    >
      <form
        id="discover-market"
        onSubmit={(e) => {
          e.preventDefault();
          if (!ready || busy) return;
          const { beforeSend, active } = screen.capture();
          discover.mutate(
            { scope, beforeSend },
            {
              onSuccess: () => {
                if (active()) done(scope);
              },
            },
          );
        }}
      >
        {screen.left && (
          <p className="warning" role="alert">
            {t('This review has closed. Review the action again.')}
          </p>
        )}
        <fieldset className="stack" disabled={busy}>
          <ScopeSelect
            value={scope}
            change={(next) => {
              setScope(next);
              discover.reset();
            }}
          />
          {special && (
            <>
              <QueryNotice query={query} label={t('Instrument families')} />
              {query.data && (
                <SelectField
                  label={scope.segment === 'OPTION' ? t('Option family') : t('Event series')}
                  value={scope.family ?? ''}
                  required
                  onChange={(e) => setScope({ ...scope, family: e.target.value })}
                >
                  <option value="">{t('Choose a family')}</option>
                  {query.data.families.map((id) => (
                    <option key={id} value={id}>
                      {id}
                    </option>
                  ))}
                </SelectField>
              )}
              {query.data?.families.length === 0 && (
                <p>{t('No families returned for this market.')}</p>
              )}
            </>
          )}
          <Failure error={discover.error} write />
        </fieldset>
      </form>
    </Modal>
  );
}
