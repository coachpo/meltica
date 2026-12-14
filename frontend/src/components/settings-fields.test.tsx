import { render, screen } from '@testing-library/react';
import { expect, it } from 'vitest';
import { initialValues, readValues } from '@/lib/configuration';
import { SettingsFields } from './settings-fields';

it('shows the boolean the guided form will submit, or explicitly marks an unrepresentable draft', () => {
  const schema = [{ name: 'send_summary', type: 'bool', required: false }];
  const field = (raw: string) => {
    const values = initialValues(schema, { send_summary: raw });
    const result = readValues(schema, values);
    return {
      form: (
        <SettingsFields
          schema={schema}
          values={values}
          errors={result.fields}
          submitted={false}
          change={() => {}}
        />
      ),
      result,
    };
  };
  const yes = field(' true ');
  expect(yes.result.config.send_summary).toBe(true);
  const { rerender } = render(yes.form);
  const input = screen.getByRole('combobox', { name: 'send_summary' });
  expect(input).toHaveValue('true');
  const no = field(' false ');
  rerender(no.form);
  expect(no.result.config.send_summary).toBe(false);
  expect(input).toHaveValue('false');
  const invalid = field('not a boolean');
  rerender(invalid.form);
  expect(invalid.result.fields.send_summary).toBe('Choose true or false.');
  expect(input).toHaveAttribute('aria-invalid', 'true');
  expect(screen.getByText('Choose true or false.')).toBeVisible();
  rerender(field('').form);
  expect(input).toHaveValue('');
  expect(input).toHaveAttribute('aria-invalid', 'false');
});

it('keeps decimal settings in the exact notation supplied to the gateway', () => {
  const schema = [{ name: 'reference', type: 'decimal', required: true }];
  for (const reference of ['100.000000000000000001', '0.005', '1e-8', '9007199254740993']) {
    const values = initialValues(schema, { reference });
    expect(readValues(schema, values)).toEqual({ config: { reference }, fields: {} });
  }
  expect(readValues(schema, { reference: '0.3%' }).fields.reference).toBe(
    'Enter a decimal number.',
  );
  expect(readValues([{ ...schema[0], type: 'float' }], { reference: '0.3' }).config.reference).toBe(
    0.3,
  );
});

it('rejects a lossy numeric setting but not an exact decimal string', () => {
  const number = { name: 'level', type: 'number', required: true };
  for (const level of ['1e-400', '-1e-401', '1.00000000000000001', '9007199254740993']) {
    expect(readValues([number], { level }).fields.level).toContain('precision');
  }
  expect(readValues([number], { level: '-0.15e2' }).config.level).toBe(-15);
  expect(
    readValues([{ ...number, type: 'decimal' }], { level: '1.00000000000000001' }).config.level,
  ).toBe('1.00000000000000001');
});
