'use client';
import { WorkspaceLink as Link } from '@/components/workspace-link';
import { useLocale } from '@/components/providers/locale-provider';

export default function NotFound() {
  const { t } = useLocale();
  return (
    <div className="stack">
      <h1>{t('Page not found')}</h1>
      <p>{t('There is no workspace at this address.')}</p>
      <div>
        <Link href="/">{t('Return to runtime overview')}</Link>
      </div>
    </div>
  );
}
