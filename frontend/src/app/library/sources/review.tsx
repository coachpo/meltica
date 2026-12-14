'use client';
import { useLocale } from '@/components/providers/locale-provider';
import { resourceLabel } from '@/lib/display';
import { Digest, Notice } from '@/components/feedback';
import { ConfirmDialog } from '@/components/confirm-dialog';
import { Records } from '@/components/records';
import { SourceOrigin } from '@/components/source-origin';
import { useRegisterSource } from '@/lib/hooks/use-sources';
import type { ReviewedRegistration } from '@/lib/api/sources';
import type { SourceReview } from '@/lib/types';
import { AliasReview } from '../alias-review';
import { SourceFacts } from './subscription';

export function RegistrationDialog({
  review,
  close,
  done,
}: {
  review: ReviewedRegistration;
  close: () => void;
  done: (receipt: SourceReview) => void;
}) {
  const { t } = useLocale();
  const register = useRegisterSource();
  const { plan } = review;
  return (
    <ConfirmDialog
      configWrite
      title={t('Confirm registration')}
      size="wide"
      action={t('Register revisions')}
      summary={plan.source.name}
      destructive={
        plan.affected.some((i) => i.running && !i.dryRun) || plan.aliases.some((a) => !!a.previous)
      }
      blocked={
        plan.nextRegistryRevision === plan.registryRevision ? t('No registry changes') : undefined
      }
      expireOnConflict
      onClose={close}
      onConfirm={(beforeSend) => register.mutateAsync({ review, beforeSend })}
      onSuccess={(receipt) => {
        done(receipt);
        close();
      }}
    >
      <SourceFacts source={plan.source} />
      <Notice tone="warning">
        {t(
          'Registration runs module initialization. Only register scripts you trust. No instance will start or switch now.',
        )}
      </Notice>
      {!!plan.claims.length && (
        <section className="stack-sm">
          <h3>{t('Reserve names for this publisher')}</h3>
          <div className="cluster">
            {plan.claims.map((name) => (
              <code className="tag" key={name}>
                {resourceLabel(name)}
              </code>
            ))}
          </div>
          <p>
            {t(
              'These names stay reserved even if you remove the source or delete all its revisions. Local uploads remain available.',
            )}
          </p>
        </section>
      )}
      <section className="stack-sm">
        <h3>{t('Selected revisions')}</h3>
        <Records
          label={t('Selected revisions')}
          items={plan.revisions}
          identify={(row) => row.hash}
          dense
          columns={[
            {
              title: t('Strategy'),
              width: '28%',
              cell: (r) => (
                <div className="stack-sm">
                  <bdi>{resourceLabel(r.name)}</bdi>
                  <code>{resourceLabel(r.tag)}</code>
                </div>
              ),
            },
            { title: t('Revision hash'), width: '42%', cell: (r) => <code>{r.hash}</code> },
            {
              title: t('Registration source'),
              cell: (r) => (
                <div className="stack-sm">
                  {r.added ? (
                    <>
                      <strong>{t('New revision')}</strong>
                      <span className="hint">
                        {t('Contract {version}', { version: r.contract })}
                      </span>
                    </>
                  ) : (
                    <>
                      <strong>{t('Already registered')}</strong>
                      <SourceOrigin origin={r.origin} contract={r.contract} />
                    </>
                  )}
                </div>
              ),
            },
          ]}
        />
      </section>
      <AliasReview aliases={plan.aliases} kept={plan.kept} affected={plan.affected} />
      <details>
        <summary>{t('Registry')}</summary>
        <div className="stack-sm">
          <span className="label">{t('Current')}</span>
          <Digest full value={plan.registryRevision} />
          <span className="label">{t('Proposed')}</span>
          <Digest full value={plan.nextRegistryRevision} />
        </div>
      </details>
    </ConfirmDialog>
  );
}
