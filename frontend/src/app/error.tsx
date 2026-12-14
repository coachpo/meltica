'use client';
import { useLocale } from '@/components/providers/locale-provider';

import { Button } from '@/components/ui/button';
export default function PageError({ retry }: { error: unknown; retry: () => void }) {
  const { t } = useLocale();

  return (
    <div className="stack">
      <h1>{t('Page unavailable')}</h1>
      <p role="alert">
        {t(
          'This view stopped responding. Check the current gateway state before repeating an action.',
        )}
      </p>
      <div>
        <Button onClick={retry}>{t('Reload view')}</Button>
      </div>
    </div>
  );
}
