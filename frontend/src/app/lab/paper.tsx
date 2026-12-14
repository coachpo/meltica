'use client';
import { usePaperOrderReceipt } from '@/lib/hooks/use-paper-orders';
import { useState, useRef } from 'react';
import { Button } from '@/components/ui/button';
import { useLocale } from '@/components/providers/locale-provider';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { Failure, Notice } from '@/components/feedback';
import { Field, SelectField, focusInvalid } from '@/components/fields';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import { usePaperAction } from '@/lib/hooks/use-simulations';
import { UTCInput } from '@/components/market/period';
import { priceUnit, sizeUnit, readUTC, validUTC } from '@/lib/markets';
import type { SimulationReport, SimulationOrder, SimulationIntent } from '@/lib/types';
import { decimal } from './scenario';

export function CancelPaper({
  order,
  report,
  enabled,
}: {
  order: SimulationOrder;
  report: SimulationReport;
  enabled: boolean;
}) {
  const { t, amount, label } = useLocale();
  const [review, open] = useState(false);
  const action = usePaperAction();
  return (
    <>
      <Button
        size="sm"
        variant="outline"
        disabled={
          !enabled || action.isPending || !!order.completed || !!order.cancelAt || action.isSuccess
        }
        onClick={() => open(true)}
      >
        {t(order.cancelAt || action.isSuccess ? 'Cancellation queued' : 'Cancel simulated order')}
      </Button>
      {review && (
        <ConfirmDialog
          title={t('Cancel simulated order')}
          summary={report.header.key}
          action={t('Request cancellation')}
          onClose={() => open(false)}
          blocked={
            !enabled || order.completed || order.cancelAt
              ? t('This simulated order is no longer cancelable.')
              : undefined
          }
          onConfirm={(beforeSend) =>
            action.mutateAsync({ id: report.header.id, cancel: order.id, beforeSend })
          }
        >
          <p>
            <code>{order.id}</code> · {label(order.side)} · {amount(order.quantity)}
          </p>
          <p>{t('Fills can still occur during the simulated cancellation delay.')}</p>
        </ConfirmDialog>
      )}
    </>
  );
}

const timeInForce = {
  GTC: 'Good till canceled',
  IOC: 'Immediate or cancel',
  FOK: 'Fill or kill',
} as const;

export function PaperDesk({
  report,
  active,
  enabled,
  onOrders,
}: {
  report: SimulationReport;
  active: boolean;
  enabled: boolean;
  onOrders: () => Promise<boolean>;
}) {
  const ui = useLocale();
  const { t, label, amount } = ui;
  const { header: h, instrument: i } = report;
  const action = usePaperAction();
  const scope = useReviewScope();
  const [side, setSide] = useState<SimulationIntent['side']>('BUY');
  const [type, setType] = useState<SimulationIntent['type']>('LIMIT');
  const [tif, setTIF] = useState<SimulationIntent['tif']>('GTC');
  const effectiveTif = type === 'MARKET' ? 'IOC' : type === 'POST_ONLY' ? 'GTC' : tif;
  const [price, setPrice] = useState('');
  const [quantity, setQuantity] = useState('');
  const [expires, expire] = useState('');
  const [submitted, setSubmitted] = useState(false);
  const { receipt, clear } = usePaperOrderReceipt(h.id);
  const [expanded, expand] = useState(!!receipt);
  const uncertain = receipt?.phase === 'unknown';
  const sending = action.isPending || receipt?.phase === 'sending';
  const queued = receipt?.phase === 'queued' ? receipt.orderId : undefined;
  const [checking, check] = useState<'idle' | 'loading' | 'fresh' | 'failed'>('idle');
  const quantityField = useRef<HTMLInputElement>(null);
  async function reviewOrders() {
    check('loading');
    check((await onOrders()) ? 'fresh' : 'failed');
  }
  const order = report.result.orders.find((o) => o.id === queued);

  const waiting = receipt?.phase === 'sending' && (
    <p role="status">{t('Waiting for this simulated order receipt.')}</p>
  );
  const notice = receipt && receipt.phase !== 'sending' && (
    <Notice
      tone={uncertain || (!active && !order) ? 'warning' : 'info'}
      title={
        uncertain ? t('Action not confirmed') : order ? label(order.state) : t('Paper order queued')
      }
      announce
    >
      {uncertain ? (
        <p>
          {t(
            active
              ? 'Paper order not confirmed. Check this session’s orders before placing another order.'
              : 'Paper order not confirmed. Check this session’s orders.',
          )}
        </p>
      ) : (
        <div className="cluster">
          <code>{queued}</code>
          {order?.reason && <span>{label(order.reason)}</span>}
          {!active && !order && (
            <span>{t('Queue receipt only. No matching order is visible.')}</span>
          )}
        </div>
      )}
      <div className="cluster">
        <Button variant="outline" disabled={checking === 'loading'} onClick={reviewOrders}>
          {t('View orders')}
        </Button>
        {checking === 'loading' && <span role="status">{t('Checking…')}</span>}
        {checking === 'failed' && (
          <p role="alert">
            {t(
              active && uncertain
                ? 'Orders could not be refreshed. Check the original session before preparing another order.'
                : 'Orders could not be refreshed. Check this session again.',
            )}
          </p>
        )}
        {checking === 'fresh' && (!active || (uncertain && enabled)) && (
          <Button
            variant="link"
            onClick={() => {
              clear();
              if (!active) return;
              action.reset();
              check('idle');
              quantityField.current?.focus();
              setQuantity('');
              setSubmitted(false);
            }}
          >
            {t(active ? 'Prepare a new order' : 'I checked the orders · clear notice')}
          </Button>
        )}
      </div>
    </Notice>
  );
  if (!active) return waiting || notice;
  const errors: Record<string, string> = {};
  if (!decimal(quantity, true)) errors.quantity = 'Enter a positive amount.';
  if (type !== 'MARKET' && !decimal(price, true)) errors.price = 'Enter a positive amount.';
  const expireAt = expires ? readUTC(expires) : undefined;
  if (expireAt !== undefined && !validUTC(expireAt)) errors.expires = 'Enter a valid UTC time.';
  return (
    <details
      className="sheet paper-tray"
      open={expanded}
      onToggle={(event) => expand(event.currentTarget.open)}
    >
      <summary>
        <span>
          {t('Simulated order')} · {h.key}
        </span>
        {!expanded && uncertain && <span className="warning"> · {t('Action not confirmed')}</span>}
        {!expanded && sending && <span> · {t('Submitting…')}</span>}
      </summary>
      <section className="inset stack-sm">
        <h2>{t('Simulated order')}</h2>
        {waiting}
        <p className="hint">
          {t(
            'Orders share this virtual account with the running strategy. The latency queue precedes acceptance and matching.',
          )}
        </p>
        {!enabled && (
          <Notice tone="warning">
            {t(
              'Orders are unavailable until fresh public trades and a running session are confirmed.',
            )}
          </Notice>
        )}
        <form
          className="stack-sm"
          noValidate
          onSubmit={(e) => {
            e.preventDefault();
            if (sending || !enabled || uncertain) return;
            check('idle');
            setSubmitted(true);
            if (Object.keys(errors).length) {
              focusInvalid(e.currentTarget);
              return;
            }
            action.mutate({
              id: h.id,
              beforeSend: scope.capture().beforeSend,
              intent: {
                type,
                side,
                quantity: quantity.trim(),
                price: type !== 'MARKET' ? price.trim() : undefined,
                tif: effectiveTif,
                expireAt,
              },
            });
          }}
        >
          <fieldset disabled={sending} className="form-grid min-w-0">
            <SelectField
              label={t('Side')}
              value={side}
              onChange={(e) => setSide(e.target.value as typeof side)}
            >
              <option value="BUY">{t('Buy')}</option>
              <option value="SELL">{t('Sell')}</option>
            </SelectField>
            <SelectField
              label={t('Order type')}
              value={type}
              onChange={(e) => setType(e.target.value as typeof type)}
            >
              <option value="LIMIT">{label('LIMIT')}</option>
              <option value="POST_ONLY">{label('POST_ONLY')}</option>
              {i.model !== 'longOption' && <option value="MARKET">{label('MARKET')}</option>}
            </SelectField>
            <Field
              label={t('Quantity') + ' · ' + (sizeUnit(i, ui) ?? t('Not reported'))}
              required
              inputMode="decimal"
              ref={quantityField}
              value={quantity}
              onChange={(e) => setQuantity(e.target.value)}
              error={submitted ? errors.quantity : undefined}
              hint={t('Quantity increment') + ': ' + amount(i.step)}
            />
            {type !== 'MARKET' && (
              <Field
                label={t('Limit price') + ' · ' + (priceUnit(i) ?? t('Not reported'))}
                required
                value={price}
                inputMode="decimal"
                onChange={(e) => setPrice(e.target.value)}
                error={submitted ? errors.price : undefined}
                hint={
                  i.tickBands?.length
                    ? t('The price step depends on the premium.')
                    : t('Price increment') + ': ' + amount(i.tick)
                }
              />
            )}
            <SelectField
              label={t('Time in force')}
              disabled={type !== 'LIMIT'}
              value={effectiveTif}
              onChange={(e) => setTIF(e.target.value as typeof tif)}
            >
              {Object.entries(timeInForce).map(([k, description]) => (
                <option key={k} value={k}>
                  {k} · {t(description)}
                </option>
              ))}
            </SelectField>
            <UTCInput
              label={t('Local expiry · UTC')}
              step={1}
              value={expires}
              error={submitted ? errors.expires : undefined}
              hint={t('Optional local timer, not an exchange deadline.')}
              onChange={expire}
            />
          </fieldset>
          <div>
            <Button
              type="submit"
              disabled={!enabled || sending || uncertain || checking === 'loading'}
            >
              {t(sending ? 'Submitting…' : 'Submit simulated order')}
            </Button>
          </div>
        </form>
        {!uncertain && <Failure error={action.error} write />}
        {notice}
      </section>
    </details>
  );
}
