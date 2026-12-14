import { HighlightStyle, syntaxHighlighting } from '@codemirror/language';
import { EditorView } from '@codemirror/view';
import { tags } from '@lezer/highlight';

export const syntax = syntaxHighlighting(
  HighlightStyle.define([
    { tag: [tags.comment, tags.meta], color: 'var(--quiet)', fontStyle: 'italic' },
    {
      tag: [tags.keyword, tags.modifier, tags.bool, tags.null],
      color: 'var(--danger)',
      fontWeight: '600',
    },
    { tag: [tags.variableName, tags.attributeName, tags.number], color: 'var(--info)' },
    { tag: [tags.propertyName, tags.className, tags.typeName], color: 'var(--link)' },
    { tag: [tags.string, tags.regexp, tags.escape], color: 'var(--success)' },
    { tag: tags.invalid, color: 'var(--danger)', textDecoration: 'underline wavy' },
  ]),
);

function chrome(dark: boolean) {
  return EditorView.theme(
    {
      '&': {
        height: 'auto',
        backgroundColor: 'var(--surface)',
        color: 'var(--foreground)',
        fontSize: '1rem',
      },
      '&.cm-focused': { outline: 'none' },
      '.cm-scroller': {
        height: 'var(--source-height)',
        flexShrink: '0',
        fontFamily: 'var(--geist-mono), monospace',
        fontSize: 'var(--source-size)',
        lineHeight: '1.6',
      },
      '.cm-gutters': {
        backgroundColor: 'var(--muted)',
        borderColor: 'var(--border)',
        color: 'var(--quiet)',
      },
      '.cm-content': { caretColor: 'var(--foreground)' },
      '.cm-cursor': { borderColor: 'var(--foreground)' },
      '.cm-activeLine': { backgroundColor: 'var(--muted)' },
      '.cm-activeLineGutter': { backgroundColor: 'var(--tint)', color: 'var(--foreground)' },
      '.cm-selectionBackground, &.cm-focused .cm-selectionBackground': {
        backgroundColor: 'color-mix(in srgb,var(--info) 14%,var(--surface))',
      },
      '.cm-selectionMatch, .cm-searchMatch, .cm-matchingBracket': {
        backgroundColor: 'var(--tint)',
        outline: '1px solid var(--control-border)',
      },
      '.cm-searchMatch.cm-searchMatch-selected': { outline: '2px solid var(--ring)' },
      '.cm-panels': {
        backgroundColor: 'var(--muted)',
        color: 'var(--foreground)',
        borderColor: 'var(--border)',
        flexShrink: '0',
        maxHeight: 'none',
      },
      '.cm-panel.cm-search': {
        display: 'flex',
        flexWrap: 'wrap',
        alignItems: 'center',
        gap: '.375rem',
        padding: '.5rem',
        fontSize: '0.9375rem',
        lineHeight: '1.35',
        fontFamily: 'var(--mona),sans-serif',
      },
      '.cm-panel.cm-search label': {
        display: 'inline-flex',
        alignItems: 'center',
        gap: '.375rem',
        minHeight: 'var(--target)',
        whiteSpace: 'normal',
        margin: 0,
        fontSize: '0.875rem',
      },
      '.cm-panel.cm-search input[type=checkbox]': {
        height: '1.125rem',
        width: '1.125rem',
        margin: 0,
      },
      '.cm-panel.cm-search input::placeholder': { color: 'var(--quiet)' },
      '.cm-panel.cm-search button:hover': { background: 'var(--tint)' },
      '.cm-panel.cm-search .cm-button, .cm-panel.cm-search .cm-textfield, .cm-panel.cm-search button[name=close]':
        {
          position: 'static',
          color: 'var(--foreground)',
          background: 'var(--surface)',
          border: '1px solid var(--control-border)',
          borderRadius: 'var(--r-sm)',
          fontSize: '1rem',
          padding: '0.25rem 0.5rem',
          minHeight: 'var(--target)',
          minWidth: 'var(--target)',
          maxWidth: '100%',
          margin: 0,
        },
      '.cm-panel.cm-search .cm-textfield': { flex: '1 1 12rem' },
      '.cm-panel.cm-search .cm-textfield[name=replace]': { flexBasis: '45%' },
      '.cm-panel.cm-search :focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '1px',
      },
    },
    { dark },
  );
}
export const codeTheme = { light: chrome(false), dark: chrome(true) };
