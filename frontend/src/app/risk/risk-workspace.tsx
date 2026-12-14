'use client';
import { waitForEditorReturn } from '@/lib/editor-history';
import { useContextHold } from '@/components/context-status';
import { useControlReview } from '@/lib/hooks/use-control-review';
import { useLocale } from '@/components/providers/locale-provider';

import { useId, useState, type FormEvent } from 'react';
import { Pencil, Plus, X } from 'lucide-react';
import { MissingOperationReceipt, isUnverifiedContext } from '@/lib/api/errors';
import { fetchRiskLimits } from '@/lib/api/risk';
import { useRiskLimitsQuery, useRiskStale, useUpdateRiskLimitsMutation } from '@/lib/hooks/use-risk';
import { durationKey, flattenRisk, limitChanges, riskGroups, riskValue } from '@/lib/limits';
import type { RiskConfig } from '@/lib/types';
import { Button } from '@/components/ui/button';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { Heading, Notice, QueryNotice, Refresh } from '@/components/feedback';
import { CheckField, Field, FormError, focusInvalid, useFieldVisits } from '@/components/fields';
import { LimitChanges } from '@/components/limit-changes';
import { Modal } from '@/components/modal';
import { OrderGate, AccountReview } from './order-gate';
import { useAccess } from '@/components/access';
import { Caps, EditCaps } from './caps';
import { mergeOrderTypes, parseLimits, riskDraft, type Draft } from './risk-draft';

type RiskQuery = ReturnType<typeof useRiskLimitsQuery>;

export function RiskWorkspace() {
  const ui = useLocale();
  const { t } = ui;

  const query = useRiskLimitsQuery();
  const stale = useRiskStale(query);
  const hold = useContextHold();
  const access = useAccess();
  const [editing, setEditing] = useState<RiskConfig>();
  const { data } = query;
  const limits = data && flattenRisk(data.limits);
  return (
    <div className="page-main">
      <Heading title={t('Risk limits')}>
        <Refresh queries={[query]} maxAge={30_000} unverified={stale} />
        <Button disabled={!data || stale || !!hold} onClick={() => setEditing(data?.limits)}>
          <Pencil aria-hidden />
          {t('Edit limits')}
        </Button>
      </Heading>
      <QueryNotice query={query} label={t('Risk controls')} />
      <OrderGate data={data} stale={stale} checked={query.dataUpdatedAt} />
      {data && limits && (
        <>
          <AccountReview key={access.revision} enabled={data.manualControl} />
          <section className="stack">
            <div className="stack-sm">
              <h2>{t('Configured limits')}</h2>
              <p className="muted">
                {t(
                  stale
                    ? 'These are the last known limits. Refresh before editing.'
                    : 'These values apply to every instance in this gateway. Restarting reloads the gateway configuration.',
                )}
              </p>
            </div>
            <div className="sheet divide">
              {riskGroups.map((group) => (
                <div key={group.title} className="risk-group inset">
                  <div className="stack-sm">
                    <h3>{t(group.title)}</h3>
                    <p className="hint measure">{t(group.description)}</p>
                  </div>
                  <dl className="divide">
                    {group.fields.map(([key, label, hint]) => (
                      <div key={key} className="limit-row">
                        <dt>
                          {t(label)}
                          <span className="hint block">{t(hint)}</span>
                        </dt>
                        <dd className="mono">{riskValue(key, limits[key], ui)}</dd>
                      </div>
                    ))}
                  </dl>
                </div>
              ))}
              <Caps rows={data.limits.preTrade.orders} />
            </div>
          </section>
        </>
      )}
      {editing && <RiskEditor base={editing} query={query} close={() => setEditing(undefined)} />}
    </div>
  );
}

function RiskEditor({
  base,
  query,
  close,
}: {
  base: RiskConfig;
  query: RiskQuery;
  close: () => void;
}) {
  const { t } = useLocale();

  const formId = useId();
  const mutation = useUpdateRiskLimitsMutation();
  const approval = useControlReview(fetchRiskLimits);
  const [draft, setDraft] = useState<Draft>(() => riskDraft(base));
  const [orderType, setType] = useState('');
  const [review, setReview] = useState<RiskConfig>();
  const [submitted, setSubmitted] = useState(false);
  const { visited, visit } = useFieldVisits();
  const { limits, errors } = parseLimits(draft, orderType);
  const dirty = JSON.stringify(draft) !== JSON.stringify(riskDraft(base)) || !!orderType.trim();
  const changed = !!limits && limitChanges(base, limits).length > 0;
  const conflict =
    (query.data && limitChanges(base, query.data.limits).length > 0) ||
    (approval.data && limitChanges(base, approval.data.input.limits).length > 0);

  function set<K extends keyof Draft>(key: K, value: Draft[K]) {
    setDraft((current) => ({ ...current, [key]: value }));
  }
  function addTypes() {
    set('allowedOrderTypes', mergeOrderTypes(draft.allowedOrderTypes, orderType));
    setType('');
  }
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setSubmitted(true);
    if (!limits) {
      focusInvalid(e.currentTarget);
      return;
    }
    if (changed && approval.data && !blocked) setReview(limits);
  }

  const blocked =
    mutation.error instanceof MissingOperationReceipt || isUnverifiedContext(mutation.error)
      ? t('The limits may have changed. Check the current values before starting a new review.')
      : conflict
        ? t(
            'The gateway limits changed while you were editing. Reopen this form to review the current values.',
          )
        : undefined;
  return (
    <>
      <Modal
        title={t('Edit risk limits')}
        size="wide"
        onClose={close}
        busy={mutation.isPending}
        dirty={dirty}
        footer={(dismiss) => (
          <>
            <Button variant="outline" disabled={mutation.isPending} onClick={dismiss}>
              {t('Cancel')}
            </Button>
            <Button
              type="submit"
              form={formId}
              disabled={!approval.data || !!blocked || mutation.isPending}
            >
              {t('Review changes')}
            </Button>
          </>
        )}
      >
        <form className="stack-lg" id={formId} onSubmit={submit} noValidate>
          <p className="hint">
            {t('Fields marked * are required. Changes apply to the current gateway process.')}
          </p>
          {blocked && (
            <Notice tone="warning" announce>
              {blocked}
            </Notice>
          )}
          <QueryNotice query={approval} label={t('Risk controls')} />
          {submitted && <FormError title={t('Cannot apply these limits')} errors={errors} />}
          {riskGroups.map((group) => (
            <fieldset className="fields" key={group.title}>
              <legend>{t(group.title)}</legend>
              <p className="hint">{t(group.description)}</p>
              <div className="form-grid">
                {group.fields.map(([key, label, hint]) => {
                  if (key === 'enabled' || key === 'killSwitchEnabled')
                    return (
                      <CheckField
                        key={key}
                        label={
                          <>
                            {t(label)}
                            <span className="hint block">{t(hint)}</span>
                          </>
                        }
                        checked={draft[key]}
                        onChange={(event) => set(key, event.target.checked)}
                      />
                    );
                  if (key === 'allowedOrderTypes')
                    return (
                      <div className="stack-sm col-span-full" key={key}>
                        <div className="order-type-entry">
                          <Field
                            label={t(label)}
                            hint={t(hint) + ' · ' + t('Use Enter or a comma to add a type.')}
                            value={orderType}
                            onChange={(event) => setType(event.target.value)}
                            onKeyDown={(event) => {
                              if (
                                !event.nativeEvent.isComposing &&
                                (event.key === 'Enter' || event.key === ',')
                              ) {
                                event.preventDefault();
                                addTypes();
                              }
                            }}
                          />
                          <Button variant="outline" onClick={addTypes} disabled={!orderType.trim()}>
                            <Plus aria-hidden />
                            {t('Add type')}
                          </Button>
                        </div>
                        <div className="cluster">
                          {draft.allowedOrderTypes.map((item) => (
                            <Button
                              variant="outline"
                              size="sm"
                              key={item}
                              aria-label={t('Remove {type}', { type: item })}
                              onClick={() =>
                                set(
                                  key,
                                  draft.allowedOrderTypes.filter((v) => v !== item),
                                )
                              }
                            >
                              {item}
                              <X aria-hidden />
                            </Button>
                          ))}
                        </div>
                      </div>
                    );
                  return (
                    <Field
                      key={key}
                      label={t(label)}
                      required={!durationKey(key) || (key === 'cooldown' && draft.enabled)}
                      hint={t(hint)}
                      value={draft[key]}
                      error={submitted || visited.has(key) ? errors[key] : undefined}
                      inputMode={
                        durationKey(key) || key === 'notionalCurrency' ? 'text' : 'decimal'
                      }
                      onChange={(event) => set(key, event.target.value)}
                      onBlur={() => {
                        if (draft[key] !== riskDraft(base)[key]) visit(key);
                      }}
                    />
                  );
                })}
              </div>
            </fieldset>
          ))}
          <EditCaps
            rows={draft.orders}
            errors={submitted ? errors : undefined}
            change={(rows) => set('orders', rows)}
          />
          {submitted && limits && !changed && <Notice announce>{t('No changes to apply.')}</Notice>}
        </form>
      </Modal>
      {review && (
        <ConfirmDialog
          configWrite
          title={t('Review risk changes')}
          action={t('Apply limits')}
          blocked={blocked}
          onClose={() => setReview(undefined)}
          summary={t(
            'Apply these changes to all instances now. This resets rate allowances, but an active halt stays in place.',
          )}
          onConfirm={async (beforeSend) => {
            const revision = approval.data!.revision;
            const latest = await fetchRiskLimits();
            if (limitChanges(base, latest.limits).length)
              throw new Error('Review the updated limits before saving.');
            await waitForEditorReturn();
            beforeSend();
            await mutation.mutateAsync({ input: review, revision, beforeSend });
          }}
          onSuccess={close}
        >
          <LimitChanges base={base} next={review} />
        </ConfirmDialog>
      )}
    </>
  );
}
