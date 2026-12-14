'use client';

import { CodeEditor, type CodeEditorProps } from './code-editor';
export function CodeViewer(
  props: Omit<CodeEditorProps, 'readOnly' | 'onChange' | 'onSubmitShortcut'>,
) {
  return <CodeEditor {...props} readOnly />;
}
