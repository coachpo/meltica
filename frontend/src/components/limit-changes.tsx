'use client';

import { useLocale } from '@/components/providers/locale-provider';
import { limitChanges } from '@/lib/limits';
import type { RiskConfig } from '@/lib/types';
import { Records } from './records';

export function LimitChanges({ base, next }: { base: RiskConfig; next: RiskConfig }) {
  const ui = useLocale();
  const { t, label } = ui;

  const rows = limitChanges(base, next, ui);
  return (
    <Records
      label={t('Risk limit changes')}
      items={rows}
      identify={(item) => item.title}
      empty={<p>{t('No limit changes.')}</p>}
      columns={[
        { title: t('Limit'), cell: (item) => label(item.title) },
        {
          title: t('Current'),
          cell: (item) => <span className="mono">{item.from}</span>,
        },
        {
          title: t('Proposed'),
          cell: (item) => <strong className="mono">{item.to}</strong>,
        },
      ]}
    />
  );
}
