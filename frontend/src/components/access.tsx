'use client';
import { useLocale } from '@/components/providers/locale-provider';

import { createContext, useContext, useEffect, useId, useState, type ReactNode } from 'react';
import { useQueryClient, type QueryClient } from '@tanstack/react-query';
import { queryKeys } from '@/lib/hooks/query-keys';
import { Eye, EyeOff, KeyRound } from 'lucide-react';
import { API_BASE_URL, onControlTokenRejected, setControlToken } from '@/lib/api/http';
import { Modal } from './modal';
import { Button } from './ui/button';
import { Input } from './ui/input';
import { Label } from './ui/label';
import { useToast } from './ui/toast-provider';

const AccessContext = createContext<{
  hasToken: boolean;
  revision: number;
  open: () => void;
} | null>(null);

export function useAccess() {
  const value = useContext(AccessContext);
  if (!value) throw new Error('AccessProvider missing');
  return value;
}

function endpoint() {
  try {
    const url = new URL(API_BASE_URL);
    if (
      !url.username &&
      !url.password &&
      !url.search &&
      !url.hash &&
      ['https:', 'http:'].includes(url.protocol)
    )
      return url;
  } catch {
    // Invalid settings must not be echoed: they might contain a secret.
  }
}

export const gateway = endpoint();

function clearAccess(queries: QueryClient) {
  queries.removeQueries({ queryKey: queryKeys.transfers() });
  queries.removeQueries({ queryKey: queryKeys.journal() });
  queries.removeQueries({ queryKey: queryKeys.privateStrategies() });
  queries.removeQueries({ queryKey: queryKeys.connectionDrafts() });
}

export function AccessProvider({ children }: { children: ReactNode }) {
  const queries = useQueryClient();
  const [revision, setRevision] = useState(0);
  const [hasToken, setPresent] = useState(false);
  const [open, setOpen] = useState(false);
  const { show } = useToast();

  useEffect(
    () =>
      onControlTokenRejected((reason) => {
        clearAccess(queries);
        setPresent(false);
        setRevision((n) => n + 1);
        const disabled = reason === 'disabled';
        if (disabled) {
          void queries.invalidateQueries({ queryKey: queryKeys.transferStatus() });
          void queries.invalidateQueries({ queryKey: queryKeys.riskLimits() });
        }
        show({
          variant: 'destructive',
          title: disabled ? 'Private history disabled' : 'Gateway token rejected',
          description: ({ t }) =>
            t(
              disabled
                ? 'Private data was cleared. The gateway no longer allows access to account history.'
                : 'Private data was cleared. Set a new token in Access.',
            ),
        });
      }),
    [queries, show],
  );

  function apply(value: string) {
    clearAccess(queries);
    setRevision((n) => n + 1);
    setControlToken(value);
    setPresent(Boolean(value));
    setOpen(false);
    show({
      title: value ? 'Token set for this tab' : 'Token cleared',
      description: value
        ? ({ t }) => t('The gateway checks it on the next protected request.')
        : undefined,
    });
  }

  return (
    <AccessContext.Provider value={{ hasToken, revision, open: () => setOpen(true) }}>
      {children}
      {open && <AccessForm hasToken={hasToken} onApply={apply} onClose={() => setOpen(false)} />}
    </AccessContext.Provider>
  );
}

function AccessForm({
  hasToken,
  onApply,
  onClose,
}: {
  hasToken: boolean;
  onApply: (value: string) => void;
  onClose: () => void;
}) {
  const { t } = useLocale();

  const id = useId();
  const [visible, setVisible] = useState(false);
  const [error, setError] = useState(false);
  const secure =
    gateway &&
    (gateway.protocol === 'https:' ||
      ['localhost', '127.0.0.1', '[::1]'].includes(gateway.hostname));
  return (
    <Modal title={t('Gateway access')} size="compact" onClose={onClose}>
      <p className="cluster">
        <KeyRound aria-hidden />
        <code>{gateway?.href ?? t('Invalid gateway address')}</code>
      </p>
      <p>
        {t(
          'Enter the gateway bearer token for protected changes, private history and Git sources.',
        )}
      </p>
      <p className="hint">
        {t(
          'Meltica keeps the token in memory for this tab until you clear it or reload. The gateway checks each protected request.',
        )}
      </p>
      {secure ? (
        <form
          className="stack"
          noValidate
          onSubmit={(event) => {
            event.preventDefault();
            const field = event.currentTarget.elements.namedItem('token') as HTMLInputElement;
            const value = field.value.trim();
            if (!/^[\x20-\x7e]+$/.test(value)) {
              setError(true);
              field.focus();
              return;
            }
            onApply(value);
          }}
        >
          <div className="field">
            <Label htmlFor={id}>{hasToken ? t('Replacement token') : t('Gateway token')}</Label>
            <div className="flex items-center gap-2">
              <Input
                name="token"
                id={id}
                type={visible ? 'text' : 'password'}
                required
                autoComplete="current-password"
                aria-invalid={error}
                aria-describedby={error ? `${id}-error` : undefined}
                spellCheck={false}
                data-autofocus
                onChange={() => setError(false)}
              />
              <Button
                size="icon"
                variant="outline"
                aria-label={t('Show token')}
                aria-pressed={visible}
                onClick={() => setVisible(!visible)}
              >
                {visible ? <EyeOff aria-hidden /> : <Eye aria-hidden />}
              </Button>
            </div>
            {error && (
              <span className="field-error" id={`${id}-error`} role="alert">
                {t('Enter the token on one line using printable ASCII characters.')}
              </span>
            )}
          </div>
          <div className="cluster">
            <Button type="submit">{hasToken ? t('Replace token') : t('Set token')}</Button>
            <Button variant="outline" onClick={onClose}>
              {t('Cancel')}
            </Button>
            {hasToken && (
              <Button variant="link" onClick={() => onApply('')}>
                {t('Clear token')}
              </Button>
            )}
          </div>
        </form>
      ) : (
        <p role="alert" className="danger">
          {t('Set an HTTPS or loopback gateway address before entering a token.')}
        </p>
      )}
    </Modal>
  );
}
