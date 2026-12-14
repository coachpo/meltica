'use client';

import { useId, useState } from 'react';
import { CalendarRange } from 'lucide-react';
import { TimeBounds } from '@/components/market/period';
import { focusInvalid, FormError } from '@/components/fields';
import { useLocale } from '@/components/providers/locale-provider';
import { Button } from '@/components/ui/button';
import { asPeriod, readPeriod } from '@/lib/markets';
import type { MarketSpan } from '@/lib/types';
import { timeDomain, type Domain, type Point } from './projection';

export function TimeRange({
  points,
  range,
  requested,
  onSelect,
}: {
  points: readonly Point[];
  range: Domain;
  requested?: MarketSpan;
  onSelect: (bounds: MarketSpan, next: Domain) => void;
}) {
  const { t } = useLocale();
  const [draft, setDraft] = useState<ReturnType<typeof asPeriod>>();
  const [submitted, setSubmitted] = useState(false);
  const id = useId();
  const period = draft ? readPeriod(draft) : undefined;
  const next = period?.span && timeDomain(points, period.span);
  const errors = period?.errors ?? {};
  if (period?.span && !next) errors.from = 'No loaded events in this interval.';
  function close() {
    setDraft(undefined);
    setSubmitted(false);
  }
  return (
    <details
      className="plot-controls plot-range"
      onToggle={(e) => {
        if (!e.currentTarget.open) close();
        else
          setDraft(
            asPeriod(
              requested ?? { from: points[range.start].time, to: points[range.end].time + 1 },
            ),
          );
      }}
      onKeyDown={(e) => {
        if (e.key === 'Escape' && e.currentTarget.open) {
          e.currentTarget.open = false;
          e.currentTarget.querySelector('summary')?.focus();
        }
      }}
    >
      <summary>
        <CalendarRange aria-hidden /> {t('Chart range')}
      </summary>
      {draft && (
        <form
          noValidate
          className="stack-sm"
          onSubmit={(e) => {
            e.preventDefault();
            setSubmitted(true);
            if (!period?.span || !next) {
              focusInvalid(e.currentTarget);
              return;
            }
            const parent = e.currentTarget.closest('details');
            if (parent) parent.open = false;
            onSelect(period.span, next);
          }}
        >
          {submitted && <FormError errors={errors} />}
          <fieldset className="stack-sm min-w-0" aria-describedby={id}>
            <legend>{t('Time range · UTC')}</legend>
            <p className="hint" id={id}>
              {t(
                'Filter the loaded events by chart time. All events at the start are included. The end is excluded.',
              )}
            </p>
            <TimeBounds
              value={draft}
              step={0.001}
              onChange={setDraft}
              errors={submitted ? errors : {}}
            />
          </fieldset>
          <div className="cluster">
            <Button type="submit" size="sm">
              {t('Apply range')}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() =>
                setDraft(asPeriod({ from: points[0].time, to: points[points.length - 1].time + 1 }))
              }
            >
              {t('Full chart range')}
            </Button>
          </div>
        </form>
      )}
    </details>
  );
}
