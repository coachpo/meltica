'use client';
import { createContext, useContext, useMemo, useState, type ReactNode } from 'react';
import { languageCookie, presentation, type Locale, type Presentation } from '@/lib/locale';

type Language = Presentation & { changeLanguage: (next: Locale) => void };
const LocaleContext = createContext<Language>({ ...presentation('en'), changeLanguage: () => {} });
export function LocaleProvider({ initial, children }: { initial: Locale; children: ReactNode }) {
  const [locale, setLocale] = useState(initial);
  const [persistent, setPersistent] = useState(true);
  const value = useMemo<Language>(
    () => ({
      ...presentation(locale),
      changeLanguage(next) {
        document.documentElement.lang = next;
        setLocale(next);
        try {
          const setting = languageCookie + '=' + next;
          document.cookie =
            setting +
            '; Path=/; Max-Age=31536000; SameSite=Lax' +
            (location.protocol === 'https:' ? '; Secure' : '');
          setPersistent(document.cookie.split(';').some((part) => part.trim() === setting));
        } catch {
          setPersistent(false);
        }
      },
    }),
    [locale],
  );
  return (
    <LocaleContext.Provider value={value}>
      <a className="skip-link" href="#work">
        {value.t('Skip to content')}
      </a>
      {!persistent && (
        <p role="status" className="notice warning">
          {value.t('Language could not be saved in this browser.')}
        </p>
      )}
      {children}
    </LocaleContext.Provider>
  );
}
export function useLocale() {
  return useContext(LocaleContext);
}
