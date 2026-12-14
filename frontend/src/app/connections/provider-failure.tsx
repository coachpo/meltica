import { useLocale } from '@/components/providers/locale-provider';
import { Failure, Notice } from '@/components/feedback';
import { ConnectionState } from '@/components/states';
import { ProviderProgressError } from '@/lib/api/provider-receipt';
import { resourceLabel } from '@/lib/display';

export function ProviderFailure({ error }: { error: unknown }) {
  const { t } = useLocale();
  if (!(error instanceof ProviderProgressError)) return <Failure error={error} write />;
  const subject = error.change;
  const unknown = error.status === 503;
  const startup = subject.stage === 'startup';
  return (
    <Notice
      tone="danger"
      announce
      title={t(
        unknown
          ? 'Configuration write unverified'
          : startup
            ? 'Settings saved. Startup not accepted.'
            : 'Stop incomplete',
      )}
    >
      {unknown && startup && <p>{t('Settings saved. Startup not confirmed.')}</p>}
      {subject.stage === 'dependents' && (
        <p>{t('Dependency cleanup stopped before the connection was changed.')}</p>
      )}
      <div className="cluster">
        <strong>
          {resourceLabel(subject.name)} · {subject.identifier}
        </strong>
        <ConnectionState state={subject.status} pendingStop={subject.pendingStop} />
      </div>
      <span>
        {t('Connection revision')}: <code>{subject.revision}</code>
      </span>
      {subject.dependents.length > 0 && (
        <ul className="divide">
          {subject.dependents.map((d) => (
            <li className="stack-sm" key={d.originId}>
              <span>
                <strong>{resourceLabel(d.id)}</strong>
                {!d.attempted ? ' · ' + t('Not attempted') : ''}
              </span>
              <code>{d.originId}</code>
              <span>
                {t(
                  d.pendingStop
                    ? 'Stopped locally. Cleanup or storage not confirmed.'
                    : d.running
                      ? 'Running'
                      : 'Stopped',
                )}
              </span>
            </li>
          ))}
        </ul>
      )}
      <p>
        {t(
          unknown
            ? 'Check the database before restarting the gateway. Do not repeat this change.'
            : startup
              ? 'Close this editor. Check the stored settings before starting the connection separately.'
              : 'Review the connection and each instance before another stop.',
        )}
      </p>
    </Notice>
  );
}
