import type { Metadata, Viewport } from 'next';
import localFont from 'next/font/local';
import { requestLocale } from './request-locale';
import { LocaleProvider } from '@/components/providers/locale-provider';

import { ContextAvailability } from '@/components/context-status';
import { Nav } from '@/components/nav';
import { ClientProviders } from '@/components/providers/client-providers';
import { ThemeScript } from '@/components/ui/theme-script';
import './globals.css';

const mona = localFont({
  src: '../../node_modules/@fontsource-variable/mona-sans/files/mona-sans-latin-standard-normal.woff2',
  variable: '--mona',
  weight: '200 900',
  display: 'swap',
});
const geist = localFont({
  src: '../../node_modules/@fontsource-variable/geist-mono/files/geist-mono-latin-wght-normal.woff2',
  variable: '--geist-mono',
  weight: '100 900',
  display: 'swap',
});

export async function generateMetadata(): Promise<Metadata> {
  const { t } = await requestLocale();
  return {
    title: { template: '%s · Meltica', default: 'Meltica · ' + t('Trading operations') },
    description: t(
      'Inspect running strategies, review risk limits and manage gateway connections.',
    ),
    robots: { index: false, follow: false },
    other: { 'page-type': 'software', 'site-kind': 'software', 'text-scale': 'scale' },
  };
}

export const viewport: Viewport = {
  width: 'device-width',
  initialScale: 1,
  viewportFit: 'cover',
  colorScheme: 'light dark',
  themeColor: [
    { media: '(prefers-color-scheme: light)', color: '#f2f2f2' },
    { media: '(prefers-color-scheme: dark)', color: '#111111' },
  ],
};

export default async function RootLayout({ children }: Readonly<{ children: React.ReactNode }>) {
  const { locale, t } = await requestLocale();
  return (
    <html
      lang={locale}
      data-type="software"
      data-radius="sharp"
      data-buttons="solid"
      className={`${mona.variable} ${geist.variable}`}
      suppressHydrationWarning
    >
      <head>
        <ThemeScript />
      </head>
      <body>
        <LocaleProvider initial={locale}>
          <ClientProviders>
            <div className="workspace">
              <Nav />
              <main id="work" tabIndex={-1}>
                <noscript>
                  {t('Enable JavaScript to read the gateway and manage trading strategies.')}
                </noscript>
                <ContextAvailability>{children}</ContextAvailability>
              </main>
            </div>
          </ClientProviders>
        </LocaleProvider>
      </body>
    </html>
  );
}
