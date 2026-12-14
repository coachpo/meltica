'use client';
import { useLocale } from '@/components/providers/locale-provider';
import type { MarketInstrument } from '@/lib/types';
import type { Message } from '@/lib/locale';
import type { Values } from '@/lib/configuration';
import { Field } from '@/components/fields';
import { walletUnit } from '@/lib/markets';
import type { parseScenario } from './scenario';
export function ScenarioFields({
  item,
  mode,
  scenario,
  change,
  submitted,
}: {
  item: MarketInstrument;
  mode: string;
  scenario: ReturnType<typeof parseScenario>;
  change: (edit: Values) => void;
  submitted: boolean;
}) {
  const { t } = useLocale();
  function field(name: keyof typeof scenario.raw, key: Message, unit?: string, hint?: string) {
    return (
      <Field
        label={t(key) + (unit ? ' · ' + unit : '')}
        value={scenario.raw[name]}
        onChange={(e) => change({ [name]: e.target.value })}
        required
        inputMode={name === 'seed' ? 'text' : 'decimal'}
        hint={hint}
        error={submitted ? scenario.errors[name] : undefined}
      />
    );
  }
  return (
    <>
      <fieldset className="stack-sm">
        <legend>{t('Virtual account')}</legend>
        <p className="hint">
          {t('Editable simulation assumptions, not account rates or guaranteed prices.')}
        </p>
        <div className="form-grid">
          {field('cash', 'Starting cash', walletUnit(item))}
          {item.model === 'spot' &&
            field(
              'base',
              'Starting inventory',
              item.base,
              t('Valued at the first available price.'),
            )}
          {item.model === 'future' && (
            <>
              {field('leverage', 'Leverage', '×')}
              {field(
                'maintenanceBps',
                'Maintenance rate',
                'bps',
                t('Trading stops at a maintenance breach. No liquidation fill is assumed.'),
              )}
            </>
          )}
          {field('seed', 'Random seed')}
        </div>
      </fieldset>
      <fieldset className="stack-sm">
        <legend>{t('Execution model')}</legend>
        <p className="hint">
          {t(
            '1 bp = 0.01%. Spread and slippage estimate the cost per side. Participation limits fills to a share of observed volume.',
          )}
        </p>
        {item.model === 'longOption' && (
          <p className="hint">
            {t(
              'Exercise fee: zero except Friday expiries (UTC). On Fridays the rate is capped at the lowest of the taker rate, 2 bps and 7% of payoff.',
            )}
          </p>
        )}
        <div className="form-grid">
          {field('makerBps', 'Maker fee', 'bps')}
          {field('takerBps', 'Taker fee', 'bps')}
          {item.model === 'future' &&
            item.feeds.includes('delivery') &&
            field('settlementBps', 'Settlement fee', 'bps')}
          {field('halfSpreadBps', 'Half spread', 'bps')}
          {field('slippageBps', 'Slippage', 'bps')}
          {field('participationPct', 'Volume participation', '%')}
          {field('dataLatencyMs', 'Data latency', 'ms')}
          {field('orderLatencyMs', 'Order latency', 'ms')}
          {mode === 'paper' &&
            field(
              'maxAgeMs',
              'Maximum event age',
              'ms',
              t('Older or missing events suspend matching and cancel simulated orders.'),
            )}
        </div>
      </fieldset>
    </>
  );
}
