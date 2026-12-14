'use client';
import { useLocale } from '@/components/providers/locale-provider';

import { useId, useState } from 'react';
import { Check, Laptop, Moon, Sun } from 'lucide-react';
import { themePalettes } from './ui/theme-config';
import { useTheme } from './ui/theme-provider';
import { Label } from './ui/label';
import { Input } from './ui/input';
import { Modal } from './modal';

export function Appearance({ onClose }: { onClose: () => void }) {
  const { t } = useLocale();

  const { theme, systemTheme, setTheme, palette, setPalette } = useTheme();
  const [filter, setFilter] = useState('');
  const search = useId();
  const options = themePalettes.filter((entry) =>
    (entry.label + ' ' + entry.description + ' ' + t(entry.description))
      .toLowerCase()
      .includes(filter.trim().toLowerCase()),
  );
  return (
    <Modal title={t('Appearance')} onClose={onClose}>
      <fieldset className="stack-sm">
        <legend>{t('Color mode')}</legend>
        <div className="segments">
          {(
            [
              [
                'system',
                t('System ({mode})', { mode: t(systemTheme === 'dark' ? 'Dark' : 'Light') }),
                Laptop,
              ],
              ['light', t('Light'), Sun],
              ['dark', t('Dark'), Moon],
            ] as const
          ).map(([id, label, Icon]) => (
            <label key={id}>
              <input
                className="sr-only"
                type="radio"
                name="mode"
                checked={theme === id}
                onChange={() => setTheme(id)}
              />
              <Icon aria-hidden />
              {label}
            </label>
          ))}
        </div>
      </fieldset>
      <div className="field">
        <Label htmlFor={search}>{t('Find palette')}</Label>
        <Input
          id={search}
          type="search"
          value={filter}
          onChange={(event) => setFilter(event.target.value)}
        />
      </div>
      <fieldset className="stack-sm">
        <legend>{t('Color palette')}</legend>
        {!options.length && <p role="status">{t('No palettes match your search.')}</p>}
        <div className="palette-options">
          {options.map(({ id, label, description }) => (
            <label className="palette-option" data-theme-palette={id} key={id}>
              <input
                type="radio"
                className="sr-only"
                name="palette"
                checked={palette === id}
                onChange={() => setPalette(id)}
              />
              <span className="palette-sample" aria-hidden>
                <i />
                <i />
                <i />
              </span>
              <span className="flex-1">
                <strong>{label}</strong>
                <span className="hint block">{t(description)}</span>
              </span>
              {palette === id && <Check aria-hidden />}
            </label>
          ))}
        </div>
      </fieldset>
    </Modal>
  );
}
