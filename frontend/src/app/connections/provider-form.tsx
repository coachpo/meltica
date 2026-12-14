'use client';
import { waitForEditorReturn } from '@/lib/editor-history';
import { useReviewScope } from '@/lib/hooks/use-review-scope';
import { useContextHold } from '@/components/context-status';
import { resourceLabel } from '@/lib/display';
import { readReview, type Reviewed } from '@/lib/api/control';
import { MissingOperationReceipt, isUnverifiedContext } from '@/lib/api/errors';
import { ProviderProgressError } from '@/lib/api/provider-receipt';
import { ProviderDependencies } from './provider-dependencies';
import { ProviderFailure } from './provider-failure';
import { useLocale } from '@/components/providers/locale-provider';

import { useId, useState, type FormEvent } from 'react';
import {
  useAdaptersQuery,
  useCreateProviderMutation,
  useUpdateProviderMutation,
} from '@/lib/hooks/use-providers';
import { initialValues, readValues, type Values } from '@/lib/configuration';
import { isSensitiveSettingKey } from '@/lib/settings';
import type { Provider, ProviderRequest } from '@/lib/types';
import { CheckField, Field, SelectField, FormError, focusInvalid } from '@/components/fields';
import { Modal } from '@/components/modal';
import { SettingsFields } from '@/components/settings-fields';
import { ProviderImpact, useProviderImpact } from '@/components/provider-impact';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { Button } from '@/components/ui/button';
import { Notice, QueryNotice } from '@/components/feedback';
import { reviewProvider, verifyProvider } from './provider-review';
import { gateway, useAccess } from '@/components/access';
import { useConnectionDraft, useHistoryCheckpoint } from './provider-draft';

export function ProviderForm({
  close,
  provider,
  preset,
  done,
}: {
  close: () => void;
  provider?: Provider;
  preset?: string;
  done: (name: string) => void;
}) {
  const { t, label } = useLocale();

  const hold = useContextHold();
  const formId = useId();
  const adapters = useAdaptersQuery();
  const access = useAccess();
  const draft = useConnectionDraft(provider, preset, access.revision);
  const [name, setName] = useState(provider?.name ?? draft.prior?.name ?? '');
  const [adapter, setAdapter] = useState(
    draft.prior?.adapter ?? provider?.identifier ?? preset ?? '',
  );
  const [enabled, setEnabled] = useState(false);
  const [clear, setClear] = useState(false);
  const [submitted, setSubmitted] = useState(false);
  const [edits, setEdits] = useState<Values>(draft.prior?.edits ?? {});
  const [review, setReview] = useState<{
    payload: ProviderRequest;
    approval?: Reviewed<Awaited<ReturnType<typeof reviewProvider>>>;
  }>();
  const [preparing, setPreparing] = useState(false);
  const [error, setError] = useState<unknown>();
  const scope = useReviewScope();
  const create = useCreateProviderMutation();
  const update = useUpdateProviderMutation();
  const outcome = update.error ?? create.error;
  const settled = outcome instanceof ProviderProgressError && outcome.change.stage === 'startup';
  const locked =
    outcome instanceof ProviderProgressError ||
    outcome instanceof MissingOperationReceipt ||
    isUnverifiedContext(outcome);
  const submitting = create.isPending || update.isPending;
  const busy = preparing || submitting;
  const meta = adapters.data?.find((item) => item.identifier === adapter);
  const same = provider?.identifier === adapter;
  const original = same ? provider?.settings : undefined;
  const keep = same && provider.credentialsConfigured && !clear;
  const schema = meta?.settingsSchema ?? [];
  const values = { ...initialValues(schema, original), ...edits };
  const credentials = schema.filter((field) => isSensitiveSettingKey(field.name));
  const options = schema.filter((field) => !isSensitiveSettingKey(field.name));
  const { config, fields } = readValues(schema, values, original, keep);
  const hasCredential = credentials.some((field) => !!values[field.name]?.trim());
  const accountChange = !!provider && (!same || clear || hasCredential);
  const impact = useProviderImpact(accountChange && review ? [review.payload.name] : []);
  const secure =
    gateway &&
    (gateway.protocol === 'https:' ||
      ['localhost', '127.0.0.1', '[::1]'].includes(gateway.hostname));
  if (!keep && hasCredential) {
    for (const field of credentials)
      if (!values[field.name]?.trim())
        fields[field.name] = 'Complete the credential set or clear all credential fields.';
  }
  for (const field of options) {
    const value = config[field.name];
    if (
      field.type === 'duration' &&
      typeof value === 'string' &&
      (!/[1-9]/.test(value) || value.startsWith('-'))
    )
      fields[field.name] = 'Enter a positive duration.';
    if (field.name === 'snapshot_depth' && typeof value === 'number' && value <= 0)
      fields[field.name] = 'Enter a positive snapshot depth.';
  }
  if (!name.trim()) fields.name = 'Provider name is required.';
  else if (name.trim() === '__proto__') fields.name = 'This name is reserved.';
  else if (['.', '..'].includes(name.trim()) || name.includes('/'))
    fields.name = 'Choose a provider name without slashes or path segments.';
  if (!meta) fields.adapter = 'Choose an available adapter.';
  const dirty =
    enabled ||
    clear ||
    !!Object.keys(edits).length ||
    name !== (provider?.name ?? '') ||
    adapter !== (provider?.identifier ?? preset ?? '');
  // A preset and an existing account both pin the original adapter.
  // Restoring a different adapter could silently select a different venue.
  const sameEntry = !(provider || preset) || adapter === (provider?.identifier ?? preset);
  const finishDraft = useHistoryCheckpoint(
    draft,
    dirty && sameEntry && !submitting && !locked && draft.access === access.revision,
    name,
    adapter,
    edits,
    schema,
  );
  function complete(name: string) {
    finishDraft();
    done(name);
  }
  const change = (key: string, value: string) => {
    setEdits({ ...edits, [key]: value });
    setError(undefined);
  };
  async function prepare(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setSubmitted(true);
    setError(undefined);
    if (busy || review || hold || locked || adapters.error) return;
    if (Object.keys(fields).length) {
      focusInvalid(e.currentTarget);
      return;
    }
    const payload = {
      name: name.trim(),
      adapter: { identifier: adapter, config },
      enabled,
      ...(same && clear ? { clearCredentials: true } : {}),
    };
    if (provider) {
      setPreparing(true);
      try {
        const { beforeSend: current } = scope.capture();
        const approval = await readReview(() => reviewProvider(provider));
        await waitForEditorReturn();
        current();
        setReview({ payload, approval });
      } catch (failure) {
        setError(failure);
      } finally {
        setPreparing(false);
      }
    } else if (enabled || hasCredential) {
      setReview({ payload });
    } else {
      // The per-call observer is removed with this editor. An old response
      // still refreshes the runtime, but cannot take over a later draft.
      create.mutate(
        { payload, beforeSend: scope.capture().beforeSend },
        { onSuccess: () => complete(payload.name), onError: setError },
      );
    }
  }

  return (
    <>
      <Modal
        title={provider ? t('Edit provider') : t('Add provider')}
        description={
          provider
            ? provider.name
            : t(
                'Choose an adapter and name this connection. The provider stays offline unless you request startup.',
              )
        }
        size="wide"
        busy={busy}
        submitting={submitting}
        onClose={() => {
          finishDraft();
          close();
        }}
        dirty={dirty && !settled}
        footer={(dismiss) => (
          <>
            <Button variant="outline" onClick={dismiss} disabled={busy}>
              {t('Cancel')}
            </Button>
            <Button
              type="submit"
              form={formId}
              disabled={busy || !!hold || locked || !!adapters.error || !adapters.data?.length}
            >
              {preparing
                ? t('Reading instances…')
                : busy
                  ? t('Saving…')
                  : provider || enabled || hasCredential
                    ? t('Review changes')
                    : t('Create provider')}
            </Button>
          </>
        )}
      >
        {hold && (
          <Notice tone="warning">
            {t('Configuration changes are paused until the gateway state is verified.')}
          </Notice>
        )}
        {draft.prior && (
          <Notice title={t('Public fields restored in this tab')} announce>
            {t(
              'Check the account and startup settings again. Credentials, removal and startup choices were not restored.',
            )}
          </Notice>
        )}
        <QueryNotice query={adapters} label={t('Adapters')} />
        {adapters.data && !adapters.data.length && (
          <Notice tone="warning">{t('No adapters are available.')}</Notice>
        )}
        <form className="stack-lg" id={formId} noValidate onSubmit={prepare}>
          <p className="hint">{t('Fields marked * are required.')}</p>
          {submitted && <FormError errors={fields} />}
          {!review && <ProviderFailure error={locked ? outcome : error} />}
          <fieldset className="form-grid" disabled={busy || locked}>
            <legend className="sr-only">{t('Provider identity')}</legend>
            <Field
              label={t('Provider name')}
              required
              data-autofocus={!provider || undefined}
              value={name}
              error={submitted ? fields.name : undefined}
              onChange={(event) => setName(event.target.value)}
              disabled={!!provider}
              autoComplete="off"
            />
            <SelectField
              label={t('Adapter')}
              required
              value={adapter}
              error={submitted ? fields.adapter : undefined}
              onChange={(event) => {
                setAdapter(event.target.value);
                setEdits({});
                setClear(false);
                setError(undefined);
                setSubmitted(false);
              }}
            >
              <option value="">{t('Select an adapter')}</option>
              {adapters.data?.map((item) => (
                <option key={item.identifier} value={item.identifier}>
                  {label(item.displayName ?? item.identifier)}
                </option>
              ))}
            </SelectField>
          </fieldset>
          {meta && (
            <>
              {provider && !same && (
                <Notice tone="warning">
                  {t(
                    'Changing the adapter replaces its settings and discards existing credentials. Recorded orders may prevent this change.',
                  )}
                </Notice>
              )}
              <fieldset className="fields" disabled={busy || locked}>
                <legend>{t('Market settings')}</legend>
                <SettingsFields
                  schema={options}
                  values={values}
                  change={change}
                  submitted={submitted}
                  errors={fields}
                />
              </fieldset>
              {!!credentials.length && (
                <fieldset className="fields" disabled={busy || locked}>
                  <legend>{t('Private account access')}</legend>
                  <p className="hint">
                    {t('Use the {keys} for balances, execution reports and order submission.', {
                      keys: t(
                        credentials.length === 3
                          ? 'API key, secret and passphrase'
                          : 'API key and secret',
                      ),
                    })}{' '}
                    {t(
                      keep
                        ? 'Leave a credential blank to keep its stored value.'
                        : 'Leave all credentials blank for public market data only.',
                    )}
                  </p>
                  <p className="hint">
                    {t(
                      'Stored credentials are redacted from responses and backups. The gateway stores them in its provider configuration.',
                    )}
                  </p>
                  {!secure && (
                    <Notice tone="warning">
                      {t('Use HTTPS or a loopback gateway address to enter credentials.')}
                    </Notice>
                  )}
                  {same && provider.credentialsConfigured && (
                    <CheckField
                      label={t('Clear stored credentials before applying these settings')}
                      checked={clear}
                      onChange={(event) => setClear(event.target.checked)}
                    />
                  )}
                  <SettingsFields
                    key={adapter}
                    schema={credentials}
                    values={values}
                    change={change}
                    submitted={submitted}
                    errors={fields}
                    keepSecrets={keep}
                    disabled={!secure}
                  />
                </fieldset>
              )}
              <CheckField
                label={t('Request startup after saving')}
                checked={enabled}
                onChange={(e) => setEnabled(e.target.checked)}
                disabled={busy || locked}
              />
            </>
          )}
          {busy && (
            <p role="status">{t(preparing ? 'Reading instances…' : 'Saving provider settings…')}</p>
          )}
        </form>
      </Modal>
      {review && (
        <ConfirmDialog
          size={accountChange ? 'default' : 'compact'}
          configWrite
          expireOnFailure
          renderFailure={(failure) => <ProviderFailure error={failure} />}
          title={provider ? t('Replace provider settings') : t('Create provider')}
          action={provider ? t('Save provider') : t('Create provider')}
          destructive={!!provider || enabled}
          blocked={
            impact.blocked ??
            (review.approval?.input.dependents.some((item) => item.running)
              ? t('Stop the running instances before changing this connection.')
              : undefined)
          }
          summary={
            resourceLabel(review.payload.name) +
            ' · ' +
            label(meta?.displayName ?? review.payload.adapter.identifier)
          }
          onClose={() => {
            setReview(undefined);
            impact.refresh();
          }}
          onConfirm={async (beforeSend) => {
            const { approval, payload } = review;
            if (approval) {
              const transferReview = await impact.verify();
              await waitForEditorReturn();
              beforeSend();
              await verifyProvider(approval.input.provider);
              await waitForEditorReturn();
              beforeSend();
              await update.mutateAsync({
                target: approval.input,
                payload,
                revision: approval.revision,
                transferReview,
                beforeSend,
              });
            } else await create.mutateAsync({ payload, beforeSend });
          }}
          onSuccess={() => complete(review.payload.name)}
        >
          <p>
            {enabled
              ? t(
                  'The gateway will request a connection to this venue. Watch the provider status for the result.',
                )
              : t('The provider will stay offline until you start it.')}
          </p>
          {provider?.running && <p>{t('Saving stops the current connection.')}</p>}
          {review.approval && <ProviderDependencies items={review.approval.input.dependents} />}
          {provider?.credentialsConfigured && (!same || clear) && (
            <p className="warning">{t('Existing credentials will be removed.')}</p>
          )}
          {hasCredential && <p>{t('New credentials will be stored by the gateway.')}</p>}
          {provider && <ProviderImpact replacing={accountChange} check={impact} />}
        </ConfirmDialog>
      )}
    </>
  );
}
