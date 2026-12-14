import type { InstanceSummary } from '@/lib/types';
import { useLocale } from '@/components/providers/locale-provider';
import { InstanceState, TradingMode } from '@/components/states';
import { resourceLabel } from '@/lib/display';

export function ProviderDependencies({ items }: { items: InstanceSummary[] }) {
  const { t } = useLocale();
  return (
    <div className="stack-sm">
      <p>
        {t('Dependent instances:')} {!items.length && t('None')}
      </p>
      {items.map((i) => (
        <div key={i.originId} className="stack-sm">
          <div className="cluster">
            <strong>{resourceLabel(i.id)}</strong>
            <InstanceState running={i.running} pendingStop={i.pendingStop} />
            <TradingMode dryRun={i.dryRun} />
          </div>
          <code>
            {i.strategySelector} · {i.aggregatedSymbols.join(', ')}
          </code>
          <span className="hint">
            {t('Origin ID')}: <code>{i.originId}</code>
          </span>
        </div>
      ))}
    </div>
  );
}
