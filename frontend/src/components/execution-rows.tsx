'use client';
import { resourceLabel } from '@/lib/display';
import type { ExecutionRecord } from '@/lib/types';
import { useLocale } from './providers/locale-provider';
import { Metadata } from './history';
import { Records } from './records';
import { Empty, Timestamp } from './feedback';

export function ExecutionRows({
  items,
  localPages = false,
}: {
  items: ExecutionRecord[];
  localPages?: boolean;
}) {
  const { t, amount, label } = useLocale();
  return (
    <Records
      label={t('Executions')}
      items={items}
      identify={(item) => item.orderId + ':' + item.executionId}
      pageSize={localPages ? 25 : undefined}
      empty={<Empty title={t('No executions recorded')} />}
      columns={[
        {
          title: t('Execution'),
          cell: (item) => (
            <>
              <code>{item.executionId}</code>
              <span className="block hint">{resourceLabel(item.provider)}</span>
            </>
          ),
        },
        { title: t('Quantity'), numeric: true, cell: (item) => amount(item.quantity) },
        { title: t('Price'), numeric: true, cell: (item) => amount(item.price) },
        {
          title: t('Fee'),
          numeric: true,
          cell: (item) =>
            item.fee === undefined
              ? t('Not reported')
              : [amount(item.fee), item.feeAsset].filter(Boolean).join(' '),
        },
        {
          title: t('Traded'),
          sort: localPages ? (item) => item.tradedAt : undefined,
          cell: (item) => <Timestamp value={item.tradedAt} />,
        },
        {
          title: t('Record'),
          cell: (item) => (
            <details>
              <summary>{t('Fill details')}</summary>
              <p>
                {t('Order ID')} <code>{item.orderId}</code>
              </p>
              <p>
                {t('Liquidity:')} {item.liquidity ? label(item.liquidity) : t('Not reported')}
              </p>
              <p>
                {t('Created')} <Timestamp value={item.createdAt} />
              </p>
              <Metadata data={item.metadata} />
            </details>
          ),
        },
      ]}
    />
  );
}
