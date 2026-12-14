'use client';
import { useLocale } from '@/components/providers/locale-provider';

import { isBoolean, type Values } from '@/lib/configuration';
import { literal } from '@/lib/display';
import { isSensitiveSettingKey } from '@/lib/settings';
import type { SettingsSchema } from '@/lib/types';
import { Field, SelectField, useFieldVisits } from './fields';
import { Records } from './records';

const labels: Record<string, string> = {
  api_key: 'API key',
  api_secret: 'API secret',
  passphrase: 'Passphrase',
  snapshot_depth: 'Snapshot depth',
  http_timeout: 'HTTP timeout',
  instrument_refresh_interval: 'Instrument refresh interval',
  recv_window: 'Receive window',
  dry_run: 'Dry run',
  base_price: 'Base price',
  grid_levels: 'Grid levels',
  grid_spacing: 'Grid spacing',
  order_size: 'Order size',
  max_delay: 'Maximum delay',
  min_delay: 'Minimum delay',
  log_prefix: 'Log prefix',
  logger_prefix: 'Log prefix',
  max_open_orders: 'Maximum open orders',
  spread_bps: 'Spread',
  window_size: 'Moving average window',
  cooldown: 'Cooldown',
  deviation_threshold: 'Deviation threshold',
  momentum_threshold: 'Momentum threshold',
  lookback_period: 'Lookback window',
};

export function SettingsFields({
  schema,
  values,
  change,
  errors,
  submitted,
  keepSecrets = false,
  disabled = false,
}: {
  schema: SettingsSchema[];
  values: Values;
  change: (name: string, value: string) => void;
  errors: Values;
  submitted: boolean;
  keepSecrets?: boolean;
  disabled?: boolean;
}) {
  const { t, label } = useLocale();

  const { visited, visit } = useFieldVisits();
  return (
    <div className="form-grid">
      {schema.map((field) => {
        const { name } = field;
        const secret = isSensitiveSettingKey(name);
        const props = {
          label: Object.hasOwn(labels, name) ? label(labels[name]) : name,
          required: field.required && !(secret && keepSecrets),
          hint: field.description ? label(field.description) : undefined,
          value: values[name] ?? '',
          error: submitted || visited.has(name) ? errors[name] : undefined,
          disabled,
          onBlur: () => {
            if (values[name]) visit(name);
          },
        };
        if (isBoolean(field)) {
          const invalid = !['', 'true', 'false'].includes(props.value);
          return (
            <SelectField
              {...props}
              key={name}
              error={invalid ? 'Choose true or false.' : props.error}
              onChange={(event) => change(name, event.target.value)}
            >
              {invalid && (
                <option value={props.value} disabled>
                  {t('Invalid value')}
                </option>
              )}
              <option value="">{t('Not set')}</option>
              <option value="true">{t('True')}</option>
              <option value="false">{t('False')}</option>
            </SelectField>
          );
        }
        return (
          <Field
            key={name}
            {...props}
            secret={secret}
            inputMode={
              /^(float|double|integer|int|number|decimal)$/i.test(field.type) ? 'decimal' : 'text'
            }
            spellCheck={false}
            onChange={(event) => change(name, event.target.value)}
          />
        );
      })}
    </div>
  );
}

export function SchemaTable({ schema }: { schema: SettingsSchema[] }) {
  const { t, label } = useLocale();

  return (
    <Records
      label={t('Configuration fields')}
      items={schema}
      identify={(field) => field.name}
      dense
      empty={<p className="hint">{t('No configuration fields.')}</p>}
      columns={[
        { title: t('Field'), cell: (field) => <code>{field.name}</code>, width: '23%' },
        { title: t('Type'), cell: (field) => <code>{field.type}</code>, width: '13%' },
        {
          title: t('Required'),
          cell: (field) => (field.required ? t('Yes') : t('No')),
          width: '13%',
        },
        {
          title: t('Default'),
          cell: (field) =>
            isSensitiveSettingKey(field.name) && field.default ? (
              t('Redacted')
            ) : (
              <code>
                {field.default === undefined ? t('Not reported') : literal(field.default)}
              </code>
            ),
          width: '16%',
        },
        {
          title: t('Purpose'),
          cell: (field) => (
            <span className="hint">
              {field.description ? label(field.description) : t('Not reported')}
            </span>
          ),
        },
      ]}
    />
  );
}
