'use client';

import {
  createContext,
  useContext,
  useEffect,
  useLayoutEffect,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from 'react';
import {
  DEFAULT_THEME_PALETTE,
  isThemePalette,
  MEDIA,
  MODE_KEY,
  PALETTE_KEY,
  type ThemePalette,
} from './theme-config';

export type ThemePreference = 'light' | 'dark' | 'system';

type Appearance = {
  palette: ThemePalette;
  theme: ThemePreference;
  systemTheme: 'light' | 'dark';
  resolvedTheme: 'light' | 'dark';
  setPalette: (value: ThemePalette) => void;
  setTheme: (value: ThemePreference) => void;
};

const ThemeContext = createContext<Appearance | null>(null);

function subscribe(listener: () => void) {
  const media = window.matchMedia(MEDIA);
  media.addEventListener('change', listener);
  return () => media.removeEventListener('change', listener);
}

function preference() {
  return window.matchMedia(MEDIA).matches ? 'dark' : 'light';
}

function read(key: string) {
  try {
    return window.localStorage.getItem(key);
  } catch {
    return null;
  }
}

function persist(key: string, value: string | null) {
  try {
    if (value) window.localStorage.setItem(key, value);
    else window.localStorage.removeItem(key);
  } catch {
    // When storage is blocked this tab still has a functioning theme.
  }
}

function savedTheme(): ThemePreference {
  const mode = read(MODE_KEY);
  return mode === 'light' || mode === 'dark' ? mode : 'system';
}

function savedPalette() {
  const value = read(PALETTE_KEY);
  return isThemePalette(value) ? value : DEFAULT_THEME_PALETTE;
}

export function ThemeProvider({ children }: { children: ReactNode }) {
  const [theme, setMode] = useState(savedTheme);
  const [palette, changePalette] = useState(savedPalette);
  const systemTheme = useSyncExternalStore(subscribe, preference, () => 'light' as const);
  const resolvedTheme = theme === 'system' ? systemTheme : theme;

  useLayoutEffect(() => {
    const root = document.documentElement;
    root.dataset.themePalette = palette;
    root.dataset.themePreference = theme;
    root.dataset.theme = resolvedTheme;
    root.classList.toggle('dark', resolvedTheme === 'dark');
    const scheme = document.querySelector<HTMLMetaElement>('meta[name="color-scheme"]');
    if (scheme) scheme.content = theme === 'system' ? 'light dark' : theme;
  }, [palette, theme, resolvedTheme]);

  useEffect(() => {
    const sync = (event: StorageEvent) => {
      if (!event.key || event.key === MODE_KEY) setMode(savedTheme());
      if (!event.key || event.key === PALETTE_KEY) changePalette(savedPalette());
    };
    window.addEventListener('storage', sync);
    return () => window.removeEventListener('storage', sync);
  }, []);

  return (
    <ThemeContext.Provider
      value={{
        theme,
        palette,
        resolvedTheme,
        systemTheme,
        setPalette(value) {
          changePalette(value);
          persist(PALETTE_KEY, value);
        },
        setTheme(value) {
          setMode(value);
          persist(MODE_KEY, value === 'system' ? null : value);
        },
      }}
    >
      {children}
    </ThemeContext.Provider>
  );
}

export function useTheme() {
  const theme = useContext(ThemeContext);
  if (!theme) throw new Error('useTheme must be used within a ThemeProvider');
  return theme;
}
