export const themePalettes = [
  { id: 'lunar', label: 'Lunar bronze', description: 'Graphite and bronze' },
  { id: 'claude', label: 'Claude', description: 'Warm paper and terracotta' },
  { id: 'amber-minimal', label: 'Amber Minimal', description: 'Sand and amber' },
  { id: 'corporate', label: 'Corporate', description: 'Slate and ink blue' },
  { id: 'modern-minimal', label: 'Modern Minimal', description: 'Chalk and charcoal' },
  { id: 'claymorphism', label: 'Claymorphism', description: 'Clay and burnt orange' },
  { id: 'art-deco', label: 'Art Deco', description: 'Ivory and deep teal' },
  { id: 'cyberpunk', label: 'Cyberpunk', description: 'Carbon and rose' },
  { id: 'ghibli-studio', label: 'Ghibli Studio', description: 'Linen and moss' },
  { id: 'vs-code', label: 'VS Code', description: 'Steel and azure' },
] as const;

export type ThemePalette = (typeof themePalettes)[number]['id'];
export const DEFAULT_THEME_PALETTE: ThemePalette = 'lunar';
export const MODE_KEY = 'meltica-theme';
export const PALETTE_KEY = 'meltica-theme-palette';
export const MEDIA = '(prefers-color-scheme: dark)';

export function isThemePalette(value: unknown): value is ThemePalette {
  return themePalettes.some((palette) => palette.id === value);
}
