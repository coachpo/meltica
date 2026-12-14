import { DEFAULT_THEME_PALETTE, MEDIA, MODE_KEY, PALETTE_KEY, themePalettes } from './theme-config';

// Use the same keys as ThemeProvider, before the first paint. Only these
// build-time constants are interpolated; stored strings stay data.
const init = `(() => {
  try {
    const root = document.documentElement;
    const mode = localStorage.getItem('${MODE_KEY}');
    const palette = localStorage.getItem('${PALETTE_KEY}');
    const dark = mode === 'dark' || (mode !== 'light' && matchMedia('${MEDIA}').matches);
    root.dataset.themePalette = ${JSON.stringify(themePalettes.map(({ id }) => id))}.includes(palette) ? palette : '${DEFAULT_THEME_PALETTE}';
    root.classList.toggle('dark', dark);
    root.dataset.theme = dark ? 'dark' : 'light';
  } catch {}
})();`;

export function ThemeScript() {
  return <script dangerouslySetInnerHTML={{ __html: init }} />;
}
