'use client';
import { useState } from 'react';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { ArrowRightLeft } from 'lucide-react';
import { useLocale } from '@/components/providers/locale-provider';
import { useAdaptersQuery, useProvidersQuery } from '@/lib/hooks/use-providers';
import { useInspectAccount, useReviewTransfer } from '@/lib/hooks/use-transfers';
import type { Provider, TransferProfile, TransferReview } from '@/lib/types';
import { connectionHref, resourceLabel } from '@/lib/display';
import { Button } from '@/components/ui/button';
import { Failure, Notice, QueryNotice, Timestamp } from '@/components/feedback';
import { Field, SelectField, focusInvalid, FormError } from '@/components/fields';
import { wallet } from '@/lib/wallet';
import { eligible, instruction, unchanged } from './terms';
import { Identity } from './details';

interface Reviewed {
  value: TransferReview;
  revision: string;
}
interface AccountSnapshot {
  value: TransferProfile;
  revision: string;
  at: number;
}
interface Props {
  provider: string;
  change: (name: string) => void;
  review: (result: Reviewed) => void;
}

function Input({
  profile,
  provider,
  review,
  blocked,
}: {
  profile: TransferProfile;
  provider: Provider;
  review: Props['review'];
  blocked: boolean;
}) {
  const ui = useLocale();
  const { t } = ui;
  const preview = useReviewTransfer();
  const [from, selectFrom] = useState('');
  const [to, selectTo] = useState('');
  const [asset, setAsset] = useState('');
  const [amount, setAmount] = useState('');
  const [submitted, setSubmitted] = useState(false);
  const [changed, requireInspection] = useState(false);
  const { intent, errors } = instruction(profile, { from, to, asset, amount });
  const busy = preview.isPending;
  const route = (source: string, target: string) =>
    profile.routes.some((route) => route.from === source && route.to === target);
  function name(key: string, supported: boolean) {
    const value = wallet(key, ui);
    return supported ? value : value + ' · ' + t('Unavailable');
  }
  return (
    <form
      className="stack"
      noValidate
      onSubmit={(e) => {
        e.preventDefault();
        if (busy || blocked || changed) return;
        setSubmitted(true);
        if (Object.keys(errors).length) {
          focusInvalid(e.currentTarget);
          return;
        }
        preview.mutate(intent, {
          onSuccess: (value) => {
            if (!unchanged(profile, value)) {
              requireInspection(true);
              return;
            }
            review({ value, revision: provider.revision });
          },
        });
      }}
    >
      <h3>{t('Direct transfer')}</h3>
      {submitted && <FormError errors={errors} />}
      <fieldset className="stack min-w-0" disabled={busy || changed || blocked}>
        <div className="form-grid">
          <SelectField
            required
            label={t('Source wallet')}
            value={from}
            error={submitted ? errors.from : undefined}
            onChange={(e) => {
              selectFrom(e.target.value);
              selectTo('');
              preview.reset();
            }}
          >
            <option value="">{t('Choose source')}</option>
            {profile.wallets.map((k) => {
              const supported = profile.routes.some((r) => r.from === k);
              return (
                <option key={k} value={k} disabled={!supported}>
                  {name(k, supported)}
                </option>
              );
            })}
          </SelectField>
          <SelectField
            required
            label={t('Destination wallet')}
            value={to}
            disabled={!from}
            error={submitted ? errors.to : undefined}
            onChange={(e) => {
              selectTo(e.target.value);
              preview.reset();
            }}
          >
            <option value="">{t('Choose destination')}</option>
            {profile.wallets
              .filter((k) => k !== from)
              .map((k) => (
                <option key={k} value={k} disabled={!route(from, k)}>
                  {name(k, route(from, k))}
                </option>
              ))}
          </SelectField>
        </div>
        {route(to, from) && (
          <div>
            <Button
              variant="link"
              size="sm"
              onClick={() => {
                selectTo(from);
                selectFrom(to);
                preview.reset();
              }}
            >
              <ArrowRightLeft aria-hidden />
              {t('Reverse direction')}
            </Button>
          </div>
        )}
        <div className="form-grid">
          <Field
            label={t('Asset code')}
            value={asset}
            autoComplete="off"
            autoCapitalize="characters"
            spellCheck={false}
            required
            error={submitted ? errors.asset : undefined}
            onChange={(e) => {
              setAsset(e.target.value);
              preview.reset();
            }}
            hint={t('Use the exchange asset code, not a trading pair.')}
          />
          <Field
            label={t('Amount')}
            inputMode="decimal"
            autoComplete="off"
            value={amount}
            required
            error={submitted ? errors.amount : undefined}
            onChange={(e) => {
              setAmount(e.target.value);
              preview.reset();
            }}
            hint={t('Native units. No thousands separators or exponents.')}
          />
        </div>
        <div>
          <Button type="submit">
            {t(busy ? 'Checking balance…' : 'Check balance and review')}
          </Button>
        </div>
      </fieldset>
      <p className="hint">
        {t('This signed read checks the transferable amount. It does not move funds.')}
      </p>
      <Failure error={preview.error} title={t('Transfer not ready')} />
      {changed && (
        <Notice tone="warning" announce>
          {t('The account or its local dependencies changed. Inspect it again.')}
        </Notice>
      )}
    </form>
  );
}

function AccountForm({
  provider: p,
  review,
  readable,
}: {
  provider: Provider;
  review: Props['review'];
  readable: boolean;
}) {
  const { t } = useLocale();
  const inspect = useInspectAccount();
  const [account, setAccount] = useState<AccountSnapshot>();
  const stale = account && account.revision !== p.revision;
  const busy = inspect.isPending;
  const ready = !!p.credentialsConfigured && readable;
  return (
    <>
      <div className="between">
        <Button
          variant="outline"
          disabled={!ready || busy}
          onClick={() => {
            setAccount(undefined);
            inspect.mutate(p.name, {
              onSuccess: (value) => setAccount({ value, revision: p.revision, at: Date.now() }),
            });
          }}
        >
          {t(busy ? 'Inspecting account…' : account ? 'Inspect again' : 'Inspect account')}
        </Button>
        <Link href={connectionHref(p.name, 'settings')}>{t('Provider settings')}</Link>
      </div>
      {!p.credentialsConfigured ? (
        <Notice tone="warning">
          {t(
            'This provider has no private credentials. Market data access alone cannot authorize a transfer.',
          )}
        </Notice>
      ) : (
        <p className="hint">
          {t(
            'Inspection sends a signed account read. It does not start the provider or move funds.',
          )}
        </p>
      )}
      <Failure error={inspect.error} title={t('Could not inspect account')} />
      {account && (
        <>
          <p className="hint" role="status">
            {t('Account inspected')} · {resourceLabel(account.value.provider)} ·{' '}
            <Timestamp value={account.at} />
          </p>
          <Identity profile={account.value} />
          {stale && (
            <Notice tone="warning" announce>
              {t('The connection changed. Inspect the account again.')}
            </Notice>
          )}
          {eligible(account.value) ? (
            <Input
              profile={account.value}
              provider={p}
              review={review}
              blocked={!!stale || !ready}
            />
          ) : (
            <Notice tone="warning">
              {t('No transfer route is authorized for this account and key.')}
            </Notice>
          )}
        </>
      )}
    </>
  );
}

export function Prepare({ provider, change, review }: Props) {
  const { t } = useLocale();
  const providers = useProvidersQuery();
  const adapters = useAdaptersQuery();
  const selected = providers.data?.rows.find((p) => p.name === provider);
  const route = adapters.data?.find((a) => a.identifier === selected?.identifier);
  const supported = route?.capabilities.includes('manual-transfers');
  const ready = [providers, adapters].every(
    (q) => q.data && !q.error && q.fetchStatus !== 'paused',
  );
  return (
    <section className="sheet inset stack">
      <h2>{t('Inspect a connection')}</h2>
      <QueryNotice query={providers} label={t('Providers')} />
      <QueryNotice query={adapters} label={t('Adapters')} />
      {providers.data && (
        <SelectField
          label={t('Provider')}
          value={provider}
          onChange={(e) => change(e.target.value)}
        >
          <option value="">{t('Choose a provider')}</option>
          {provider && !selected && (
            <option value={provider}>
              {resourceLabel(provider)} · {t('Unavailable')}
            </option>
          )}
          {providers.data.rows.map((p) => (
            <option key={p.name} value={p.name}>
              {resourceLabel(p.name)} · {p.adapter}
            </option>
          ))}
        </SelectField>
      )}
      {providers.data?.rows.length === 0 && <Link href="/connections">{t('Add a provider')}</Link>}
      {selected && supported && (
        <AccountForm key={selected.name} provider={selected} review={review} readable={ready} />
      )}
      {ready && selected && !supported && (
        <Notice tone="warning">{t('This adapter does not support internal transfers.')}</Notice>
      )}
      {ready && provider && !selected && (
        <Notice tone="warning">
          {t('Provider not found. Its previous records remain in the journal.')}
        </Notice>
      )}
    </section>
  );
}

export type { Reviewed };
