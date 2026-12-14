'use client';
import { useHydrated } from '@/lib/hooks/use-hydrated';
import { useWorkspacePosition } from '@/lib/hooks/use-workspace-position';

import { WorkspaceLink as Link } from '@/components/workspace-link';
import { usePathname } from 'next/navigation';
import { useLocale } from './providers/locale-provider';
import type { Message } from '@/lib/locale';
import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import {
  Activity,
  ArrowLeftRight,
  ScrollText,
  ChartNoAxesCombined,
  FlaskConical,
  Languages,
  ArchiveRestore,
  Blocks,
  BookOpen,
  Cable,
  Check,
  KeyRound,
  Menu,
  Palette,
  Shield,
  type LucideIcon,
} from 'lucide-react';
import { gateway, useAccess } from './access';
import { Appearance } from './theme-toggle';
import { Modal } from './modal';
import { Button } from './ui/button';
import { cn } from '@/lib/utils';

const navigation: { name: Message; links: [string, Message, LucideIcon][] }[] = [
  {
    name: 'Operations',
    links: [
      ['/', 'Overview', Activity],
      ['/instances', 'Instances', Blocks],
      ['/orders', 'Order journal', ScrollText],
      ['/risk', 'Risk limits', Shield],
    ],
  },
  {
    name: 'Research',
    links: [
      ['/markets', 'Market data', ChartNoAxesCombined],
      ['/lab', 'Simulations', FlaskConical],
    ],
  },
  {
    name: 'Setup',
    links: [
      ['/library', 'Strategy library', BookOpen],
      ['/connections', 'Connections', Cable],
      ['/transfers', 'Transfers', ArrowLeftRight],
      ['/recovery', 'Backup & restore', ArchiveRestore],
    ],
  },
];

function Brand() {
  const { t } = useLocale();
  return (
    <Link href="/" className="brand" aria-label={t('Meltica overview')}>
      <svg viewBox="0 0 24 24" width="28" height="28" aria-hidden>
        <path
          fill="currentColor"
          d="M2.5 21.5V12a9.5 9.5 0 0 1 19 0v9.5h-6V12a3.5 3.5 0 0 0-7 0v9.5z"
        />
        <path stroke="currentColor" strokeWidth="2.5" d="M12 14v7.5" />
      </svg>
      <span>Meltica</span>
    </Link>
  );
}

function Navigation({ onNavigate }: { onNavigate?: () => void }) {
  const pathname = usePathname();
  const { t } = useLocale();
  return (
    <nav aria-label={t('Workspaces')}>
      {navigation.map(({ name, links }) => (
        <div key={name}>
          <p className="nav-group">{t(name)}</p>
          <ul>
            {links.map(([href, title, Icon]) => {
              const current = pathname === href || pathname.startsWith(href + '/');
              return (
                <li key={href}>
                  <Link
                    className="nav-link"
                    href={href}
                    aria-current={current ? 'page' : undefined}
                    onNavigate={onNavigate}
                  >
                    <Icon aria-hidden />
                    {t(title)}
                  </Link>
                </li>
              );
            })}
          </ul>
        </div>
      ))}
    </nav>
  );
}

export function Nav() {
  useWorkspacePosition();
  const ready = useHydrated();
  const { t, changeLanguage, locale } = useLocale();
  const pathname = usePathname();
  useEffect(() => {
    const titles: Record<string, Message> = {
      '/': 'Strategy operations',
      '/connections/adapters': 'Adapter catalog',
      '/markets/archive': 'Local archive',
    };
    const route = navigation
      .flatMap((n) => n.links)
      .find(([href]) => pathname === href || pathname.startsWith(href + '/'));
    document.title = t(titles[pathname] ?? route?.[1] ?? 'Page not found') + ' · Meltica';
  }, [t, pathname]);
  const target = locale === 'en' ? 'zh-CN' : 'en';
  const language = target === 'zh-CN' ? '简体中文' : 'English';
  const [panel, setPanel] = useState<'menu' | 'appearance'>();
  const { hasToken, open } = useAccess();
  const menuOpen = useRef(false);
  useLayoutEffect(() => {
    // At a wider breakpoint the native dialog cannot return focus to
    // the now-hidden menu toggle. Respect any other focus destination.
    if (menuOpen.current && !panel && document.activeElement === document.body)
      document.getElementById('work')?.focus({ preventScroll: true });
    menuOpen.current = panel === 'menu';
  }, [panel]);
  function close() {
    setPanel(undefined);
  }
  return (
    <>
      <header className="rail">
        <div className="rail-brand">
          <Brand />
        </div>
        <div className="rail-nav">
          <Navigation />
        </div>
        <div className="rail-tools">
          <div className="rail-address">
            <span>{t('Gateway')}</span>
            <span className="mono">{gateway?.host ?? t('Invalid address')}</span>
          </div>
          <button
            disabled={!ready}
            type="button"
            className="nav-link language"
            lang={target}
            aria-label={language}
            title={language}
            onClick={() => changeLanguage(target)}
          >
            <Languages aria-hidden />
            <span>{language}</span>
            <b aria-hidden>{target === 'zh-CN' ? '中' : 'EN'}</b>
          </button>
          <button
            disabled={!ready}
            className="nav-link"
            onClick={() => setPanel('appearance')}
            aria-label={t('Appearance')}
            aria-haspopup="dialog"
          >
            <Palette aria-hidden />
            <span>{t('Appearance')}</span>
          </button>
          <button
            disabled={!ready}
            className={cn('nav-link', hasToken && 'has-token')}
            onClick={open}
            aria-haspopup="dialog"
            aria-label={t(hasToken ? 'Access · token set' : 'Access · no token')}
          >
            <KeyRound aria-hidden />
            <span>{t('Access')}</span>
            {hasToken && <Check aria-hidden />}
          </button>
          <Button
            className="menu-toggle"
            size="icon"
            variant="ghost"
            aria-label={t('Open navigation')}
            aria-haspopup="dialog"
            aria-expanded={panel === 'menu'}
            onClick={() => setPanel('menu')}
          >
            <Menu aria-hidden />
          </Button>
        </div>
      </header>
      {panel === 'appearance' && <Appearance onClose={close} />}
      {panel === 'menu' && (
        <Modal title={t('Workspaces')} size="menu" onClose={close}>
          <Navigation onNavigate={close} />
          <div className="rail-address">
            {t('Gateway')} <span className="mono">{gateway?.host ?? t('Invalid address')}</span>
          </div>
        </Modal>
      )}
    </>
  );
}
