'use client';
import { useLocale } from '@/components/providers/locale-provider';
import { Field } from '@/components/fields';
import { Button } from '@/components/ui/button';
import { type Period, asPeriod, isBar, readUTC, recentRange } from '@/lib/markets';
import type { MarketSpan } from '@/lib/types';

// A combined native control can clip AM/PM or the fractional seconds
// on a narrow phone. Keep both native pickers, with one UTC meaning.
export function UTCInput({
  label,
  step,
  value,
  onChange,
  required = false,
  hint,
  error,
}: {
  label: string;
  step: number;
  value: string;
  onChange: (value: string) => void;
  required?: boolean;
  hint?: string;
  error?: string;
}) {
  const { t } = useLocale();
  const [day = '', clock = ''] = value.split('T');
  function change(d: string, time: string) {
    onChange(d || time ? d + 'T' + time : '');
  }
  const expected = required || !!value;
  return (
    <fieldset className="utc-input">
      <legend>{label}</legend>
      <div className="utc-parts">
        <Field
          type="date"
          label={t('Date')}
          required={expected}
          value={day}
          onChange={(e) => change(e.target.value, clock)}
          error={!day ? error : undefined}
        />
        <Field
          type="time"
          step={step}
          label={t('Time')}
          required={expected}
          value={clock}
          onChange={(e) => change(day, e.target.value)}
          error={day ? error : undefined}
        />
      </div>
      {hint && <p className="hint">{hint}</p>}
    </fieldset>
  );
}

export function TimeBounds({
  value,
  onChange,
  step,
  errors,
}: {
  value: Period;
  onChange: (period: Period) => void;
  step: number;
  errors: Record<string, string>;
}) {
  const { t } = useLocale();
  return (
    <div className="utc-bounds">
      <UTCInput
        step={step}
        required
        label={t('Start · inclusive')}
        value={value.from}
        onChange={(from) => onChange({ ...value, from })}
        error={errors.from}
      />
      <UTCInput
        step={step}
        required
        label={t('End · exclusive')}
        value={value.to}
        onChange={(to) => onChange({ ...value, to })}
        error={errors.to}
      />
    </div>
  );
}

export function PeriodFields({
  value,
  onChange,
  feed,
  errors = {},
  available,
  expiry,
}: {
  value: Period;
  onChange: (period: Period) => void;
  feed: string;
  errors?: Record<string, string>;
  available?: MarketSpan;
  expiry?: number;
}) {
  const { t } = useLocale();
  const step = isBar(feed) ? 60 : 0.001;
  const from = readUTC(value.from);
  const to = readUTC(value.to);
  return (
    <fieldset className="stack-sm min-w-0">
      <legend>{t('Time range · UTC')}</legend>
      <TimeBounds value={value} onChange={onChange} step={step} errors={errors} />
      {Number.isFinite(from) && Number.isFinite(to) && (
        <p className="hint">
          <SpanText span={{ from, to }} />
        </p>
      )}
      <div className="cluster">
        {available && (
          <Button variant="outline" size="sm" onClick={() => onChange(asPeriod(available))}>
            {t('Full local range')}
          </Button>
        )}
        {[1, 24, 168].map((h) => (
          <Button
            variant="outline"
            size="sm"
            key={h}
            onClick={() => onChange(asPeriod(recentRange(h, Date.now(), expiry)))}
          >
            {t(h === 1 ? 'Last hour' : h === 24 ? 'Last day' : 'Last week')}
          </Button>
        ))}
      </div>
      <p className="hint">
        {isBar(feed)
          ? t('Select whole minutes by bar open time. The close is only known one minute later.')
          : t('Times are exchange event times, not local arrival times.')}
      </p>
    </fieldset>
  );
}

export function SpanText({ span }: { span: MarketSpan }) {
  const { t, date } = useLocale();
  return (
    <span className="mono inline-flex max-w-full flex-wrap gap-x-2 gap-y-1">
      <time dateTime={new Date(span.from).toISOString()}>
        <span className="sr-only">{t('Start · inclusive')}: </span>
        {date(span.from)}
      </time>
      <time dateTime={new Date(span.to).toISOString()}>
        <span className="sr-only">{t('End · exclusive')}: </span>
        <span aria-hidden>→ </span>
        {date(span.to)}
      </time>
    </span>
  );
}
