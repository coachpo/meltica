'use client';
import { useHydrated } from '@/lib/hooks/use-hydrated';
import { Search } from 'lucide-react';
import { catchError } from 'next/error';
import { useLocale } from '@/components/providers/locale-provider';

import { useEffect, useId, useRef, useState, type ComponentType, type Ref } from 'react';
import { Button } from '@/components/ui/button';
import { CheckField } from '../fields';

export interface CodeEditorProps {
  label: string;
  value: string;
  language: 'javascript' | 'json';
  onChange?: (text: string) => void;
  readOnly?: boolean;
  onSubmitShortcut?: () => void;
  error?: string;
  height?: string;
}

export type EditorActions = { find: () => void };
export type EditorSurface = CodeEditorProps & {
  actions: Ref<EditorActions>;
  wrap: boolean;
  editorId: string;
  labelId: string;
  height: string;
};

// A loaded enhancement can still fail while constructing its extensions.
// Keep the value and the surrounding review outside that failure boundary.
const EditorBoundary = catchError(({ input }: { input: CodeEditorProps }) => (
  <EditorPanel {...input} failed />
));

export function CodeEditor(props: CodeEditorProps) {
  return (
    <EditorBoundary input={props}>
      <EditorPanel {...props} />
    </EditorBoundary>
  );
}

function EditorPanel({ failed = false, ...props }: CodeEditorProps & { failed?: boolean }) {
  const { t, label: message } = useLocale();

  const ready = useHydrated();
  const id = useId();
  const actions = useRef<EditorActions>(null);
  const [Editor, setEditor] = useState<ComponentType<EditorSurface>>();
  const [unavailable, setUnavailable] = useState(failed);
  const [plain, setPlain] = useState(false);
  const [wrap, setWrap] = useState(true);
  const {
    value,
    label,
    readOnly,
    error,
    onChange,
    onSubmitShortcut,
    height = 'clamp(14rem,40dvh,34rem)',
  } = props;
  const labelId = id + '-label';
  useEffect(() => {
    if (failed) return;
    let active = true;
    void import('./enhanced').then(
      ({ Enhanced }) => {
        if (active) setEditor(() => Enhanced);
      },
      () => {
        if (active) setUnavailable(true);
      },
    );
    return () => {
      active = false;
    };
  }, [failed]);

  return (
    <div className="stack-sm">
      <div className="between">
        <span className="field-label" id={labelId}>
          {label}
        </span>
        <div className="cluster">
          <CheckField label={t('Wrap lines')} checked={wrap} onChange={() => setWrap(!wrap)} />
          {Editor && !plain && (
            <Button
              variant="outline"
              size="icon"
              title={t('Find in document')}
              aria-label={t('Find in document')}
              onClick={() => actions.current?.find()}
            >
              <Search aria-hidden />
            </Button>
          )}
          {Editor && (
            <Button variant="outline" size="sm" onClick={() => setPlain(!plain)}>
              {plain ? t('Use code editor') : t('Use plain text')}
            </Button>
          )}
        </div>
      </div>
      {unavailable && (
        <p role="status" className="hint">
          {t('Code highlighting unavailable. Plain text is still available.')}
        </p>
      )}
      <div
        className="code-surface"
        aria-invalid={!!error}
        onKeyDownCapture={(e) => {
          if (
            onSubmitShortcut &&
            !readOnly &&
            e.target instanceof HTMLElement &&
            e.target.id === id &&
            !e.nativeEvent.isComposing &&
            (e.metaKey || e.ctrlKey) &&
            e.key === 'Enter'
          ) {
            e.preventDefault();
            e.stopPropagation();
            onSubmitShortcut();
          }
        }}
      >
        {Editor && !plain ? (
          <Editor
            {...props}
            actions={actions}
            height={height}
            editorId={id}
            labelId={labelId}
            wrap={wrap}
          />
        ) : (
          <textarea
            disabled={!ready && !readOnly}
            value={value}
            id={id}
            wrap={wrap ? 'soft' : 'off'}
            readOnly={readOnly}
            spellCheck={false}
            autoCorrect="off"
            autoCapitalize="none"
            style={{ height }}
            aria-labelledby={labelId}
            aria-invalid={!!error}
            aria-describedby={error ? id + '-error' : undefined}
            onFocus={() => setPlain(true)}
            onChange={(event) => onChange?.(event.target.value)}
          />
        )}
      </div>
      {error && (
        <p className="field-error" role="alert" id={id + '-error'}>
          {message(error)}
        </p>
      )}
    </div>
  );
}
