import { fitsWireNumber } from './numeric';
import type { Presentation } from './locale';
import { ZodError } from 'zod';

// JSON.parse keeps only the last duplicate property. In replacement documents
// that could silently erase a provider list, scope or risk control.
export function readDocument(text: string): unknown {
  if (!text.trim()) throw new Error('Paste JSON or choose a file.');
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    throw new Error('Invalid JSON. Check commas, quotes and closing brackets.');
  }

  // JSON.parse has checked the grammar. Inspect only the facts it loses:
  // duplicate names and the original number tokens. Check unpaired
  // surrogates on every decoded string, including original key names.
  // Skip quoted spans in place, including escape pairs, so a long script
  // or a quoted decimal never becomes a second document to interpret.
  const objects: Set<string>[] = [];
  const tokens = /[{}"]|-?\d[\d.eE+-]*/g;
  for (let match; (match = tokens.exec(text));) {
    const item = match[0];
    if (item === '{') {
      objects.push(new Set());
      continue;
    }
    if (item === '}') {
      objects.pop();
      continue;
    }
    if (item !== '"') {
      if (!fitsWireNumber(item))
        throw new Error('A number cannot be represented safely. Check the numeric fields.');
      continue;
    }
    let end = tokens.lastIndex;
    while (text[end] !== '"') end += text[end] === '\\' ? 2 : 1;
    tokens.lastIndex = end + 1;
    const decoded = JSON.parse(text.slice(match.index, end + 1)) as string;
    if (/[\uD800-\uDFFF]/u.test(decoded)) throw new Error('Invalid Unicode in JSON text.');
    let next = end + 1;
    while (text.charCodeAt(next) <= 32) next++;
    if (text[next] !== ':') continue;
    if (decoded === '__proto__') throw new Error('The JSON key __proto__ is reserved.');
    const keys = objects.at(-1)!;
    if (keys.has(decoded)) {
      const line = text.slice(0, match.index).split('\n').length;
      throw new Error(
        'Duplicate JSON property on line ' + line + '. Keep one value for each property.',
      );
    }
    keys.add(decoded);
  }
  return value;
}

// Keep only display-safe details, not the failed import or translated
// strings that would be stale after a language change.
export function documentProblem(error: unknown): (ui?: Presentation) => string {
  if (error instanceof ZodError) {
    const fields = error.issues
      .slice(0, 5)
      .map((issue) => ({ path: issue.path.join('.'), text: issue.message }));
    return (ui) =>
      fields
        .map(({ path, text }) => {
          const field = path || ui?.t('Document') || 'Document';
          const message = ui?.label(text) ?? text;
          return (
            field +
            ': ' +
            (ui?.locale === 'zh-CN' && message === text
              ? ui.t('Invalid field or type') + ' (' + message + ')'
              : message)
          );
        })
        .join(' · ');
  }
  const text = error instanceof Error ? error.message : 'Cannot read this document.';
  const duplicate = text.match(/^Duplicate JSON property on line (\d+)\./);
  return (ui) =>
    ui && duplicate
      ? ui.t('Duplicate JSON property on line {line}. Keep one value for each property.', {
          line: duplicate[1],
        })
      : (ui?.label(text) ?? text);
}

export function documentError(error: unknown, ui?: Presentation) {
  return documentProblem(error)(ui);
}
