'use client';
import { resourceLabel } from '@/lib/display';

import { useLocale } from '@/components/providers/locale-provider';
import type { ReactNode } from 'react';
import {
  Pin,
  CircleCheck,
  CircleDashed,
  CirclePause,
  ShieldAlert,
  TriangleAlert,
  FlaskConical,
  Radio,
  CircleX,
} from 'lucide-react';
import { canonicalHash } from '@/lib/strategy-selector';
import type { Provider, InstanceSummary, ProviderStatus, RiskState } from '@/lib/types';

export type Tone = 'ok' | 'warn' | 'alert' | 'info' | 'neutral';

export function Status({ tone = 'neutral', children }: { tone?: Tone; children: ReactNode }) {
  const Icon = {
    ok: CircleCheck,
    warn: TriangleAlert,
    alert: CircleX,
    info: CircleDashed,
    neutral: CirclePause,
  }[tone];
  return (
    <span className="status" data-tone={tone}>
      <Icon aria-hidden />
      {children}
    </span>
  );
}

export function ConnectionState({
  state,
  pendingStop,
}: {
  state: ProviderStatus;
  pendingStop?: boolean;
}) {
  const { t } = useLocale();
  if (pendingStop) return <Status tone="warn">{t('Stop not confirmed')}</Status>;
  const labels = {
    pending: ['Not started', 'neutral'],
    starting: ['Starting', 'info'],
    stopped: ['Stopped', 'neutral'],
    running: ['Running', 'ok'],
    failed: ['Failed', 'alert'],
  } as const;
  const [label, tone] = labels[state];
  return <Status tone={tone}>{t(label)}</Status>;
}

export function InstanceState({
  running,
  pendingStop,
}: {
  running: boolean | undefined;
  pendingStop?: boolean;
}) {
  const { t } = useLocale();

  if (running === undefined) return <Status tone="warn">{t('Unknown')}</Status>;
  if (pendingStop) return <Status tone="warn">{t('Stop not confirmed')}</Status>;
  return <Status tone={running ? 'ok' : 'neutral'}>{running ? t('Running') : t('Stopped')}</Status>;
}

export function TradingMode({ dryRun }: { dryRun: boolean | undefined }) {
  const { t } = useLocale();

  if (dryRun === undefined) return <Status tone="warn">{t('Mode unknown')}</Status>;
  return dryRun ? (
    <span className="status" data-tone="info">
      <FlaskConical aria-hidden />
      {t('Dry run')}
    </span>
  ) : (
    <span className="status" data-tone="warn">
      <Radio aria-hidden />
      {t('Live orders')}
    </span>
  );
}

export function RiskStatus({ state }: { state?: RiskState }) {
  const { t } = useLocale();

  if (!state) return <Status tone="warn">{t('Unknown')}</Status>;
  if (state.halted)
    return (
      <span className="status" data-tone="alert">
        <ShieldAlert aria-hidden />
        {state.circuitBreakerOpen ? t('Circuit open') : t('New orders halted')}
      </span>
    );
  return <Status tone="ok">{t('No active halt')}</Status>;
}

export function ProviderAccess({
  provider,
}: {
  provider: Pick<Provider, 'running' | 'credentialsConfigured' | 'executionReady'>;
}) {
  const { t } = useLocale();
  return (
    <>
      {t(
        !provider.credentialsConfigured
          ? 'Public data only'
          : provider.executionReady
            ? 'Private stream subscribed'
            : provider.running
              ? 'Saved credentials · private stream not ready'
              : 'Credentials stored',
      )}
    </>
  );
}

// Reusing a display alias must not make two account configurations
// indistinguishable in a review. Revisions are opaque, not credentials.
export function ProviderVersions({
  providers,
  previous,
}: {
  providers: Provider[];
  previous?: Provider[];
}) {
  const { t } = useLocale();
  if (!providers.length) return null;
  return (
    <section className="stack-sm">
      <strong>{t('Provider versions')}</strong>
      <ul className="divide">
        {providers.map((p) => {
          const prior = previous?.find((item) => item.name === p.name);
          return (
            <li key={p.name} className="stack-sm py-2">
              <div className="between">
                <strong>
                  {resourceLabel(p.name)} · {p.identifier}
                </strong>
                <ConnectionState state={p.status} pendingStop={p.pendingStop} />
              </div>
              <span className="hint">
                <ProviderAccess provider={p} />
              </span>
              <code className="text-sm">{p.revision}</code>
              {prior && prior.revision !== p.revision && (
                <p className="warning">
                  {t(
                    'Connection changed since the last view. Review this version before resuming.',
                  )}
                </p>
              )}
            </li>
          );
        })}
      </ul>
    </section>
  );
}

export function SelectorLabel({
  item,
}: {
  item: Pick<InstanceSummary, 'strategyIdentifier' | 'strategySelector' | 'strategyHash'>;
}) {
  const { t } = useLocale();
  const direct =
    canonicalHash(item.strategySelector) ??
    (item.strategySelector.startsWith(item.strategyIdentifier + '@')
      ? canonicalHash(item.strategySelector.slice(item.strategyIdentifier.length + 1))
      : undefined);
  if (!direct || direct !== item.strategyHash)
    return <code>{resourceLabel(item.strategySelector)}</code>;
  return (
    <code title={item.strategySelector} className="inline-flex items-center gap-1">
      <Pin className="size-3.5 shrink-0" aria-label={t('Direct pin')} />
      <span>{item.strategyIdentifier}</span>
    </code>
  );
}
