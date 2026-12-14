'use client';
import { useImperativeHandle, useLayoutEffect, useMemo, useRef, type CSSProperties } from 'react';
import { basicSetup } from 'codemirror';
import { openSearchPanel, search } from '@codemirror/search';
import { EditorState, StateEffect, type Extension } from '@codemirror/state';
import { EditorView } from '@codemirror/view';
import { javascript } from '@codemirror/lang-javascript';
import { json } from '@codemirror/lang-json';
import { useLocale } from '@/components/providers/locale-provider';
import { useTheme } from '@/components/ui/theme-provider';
import { codeTheme, syntax } from './code-theme';
import { editorPhrases } from './phrases';
import type { EditorSurface } from './code-editor';

type Session = {
  view: EditorView;
  text: string;
  extensions: Extension;
  listener: Extension;
  emit: EditorSurface['onChange'];
};

export function Enhanced({
  actions,
  editorId,
  labelId,
  language,
  readOnly = false,
  value,
  onChange,
  wrap,
  error,
  height,
}: EditorSurface) {
  const host = useRef<HTMLDivElement>(null);
  const active = useRef<Session | undefined>(undefined);
  const { locale } = useLocale();
  const { resolvedTheme } = useTheme();
  const invalid = !!error;
  const extensions = useMemo(
    () => [
      basicSetup,
      search({ top: true }),
      codeTheme[resolvedTheme],
      syntax,
      language === 'javascript' ? javascript() : json(),
      ...(locale === 'zh-CN' ? [EditorState.phrases.of(editorPhrases)] : []),
      ...(wrap ? [EditorView.lineWrapping] : []),
      EditorState.readOnly.of(readOnly),
      EditorView.editable.of(!readOnly),
      EditorView.contentAttributes.of({
        id: editorId,
        'aria-labelledby': labelId,
        'aria-multiline': 'true',
        'aria-readonly': String(readOnly),
        'aria-invalid': String(invalid),
        ...(invalid ? { 'aria-describedby': editorId + '-error' } : {}),
        tabindex: '0',
        autocapitalize: 'off',
        spellcheck: 'false',
      }),
    ],
    [resolvedTheme, language, locale, wrap, readOnly, editorId, labelId, invalid],
  );

  useLayoutEffect(() => {
    const current = active.current;
    if (!current) {
      const listener = EditorView.updateListener.of((update) => {
        const session = active.current;
        if (!session || !update.docChanged) return;
        session.text = update.state.doc.toString();
        session.emit?.(session.text);
      });
      const view = new EditorView({
        doc: value,
        extensions: [extensions, listener],
        parent: host.current!,
      });
      active.current = { view, text: value, extensions, listener, emit: onChange };
      return;
    }
    current.emit = onChange;
    // A React echo of a keystroke must preserve the caret and undo log.
    // A replacement file or template is a different document: install it
    // before paint and never let an earlier edit overwrite it on a timer.
    if (current.text !== value) {
      current.text = value;
      current.view.setState(
        EditorState.create({ doc: value, extensions: [extensions, current.listener] }),
      );
    } else if (current.extensions !== extensions) {
      current.view.dispatch({
        effects: StateEffect.reconfigure.of([extensions, current.listener]),
      });
    }
    current.extensions = extensions;
  }, [value, extensions, onChange]);
  useLayoutEffect(
    () => () => {
      active.current?.view.destroy();
      active.current = undefined;
    },
    [],
  );

  useImperativeHandle(
    actions,
    () => ({
      find: () => {
        if (active.current) openSearchPanel(active.current.view);
      },
    }),
    [],
  );
  return <div ref={host} style={{ '--source-height': height } as CSSProperties} />;
}
