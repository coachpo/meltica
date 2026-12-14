'use client';

import { useLocale } from '@/components/providers/locale-provider';
import { WorkspaceLink as Link } from '@/components/workspace-link';

export function ConnectionsNav({ adapters = false }: { adapters?: boolean }) {
  const { t } = useLocale();

  return (
    <nav className="tabs" aria-label={t('Connection setup')}>
      <Link className="tab" href="/connections" aria-current={adapters ? undefined : 'page'}>
        {t('Providers')}
      </Link>
      <Link
        className="tab"
        href="/connections/adapters"
        aria-current={adapters ? 'page' : undefined}
      >
        {t('Adapter catalog')}
      </Link>
    </nav>
  );
}
