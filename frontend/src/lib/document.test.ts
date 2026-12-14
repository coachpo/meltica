import { expect, it } from 'vitest';
import { readDocument } from './document';

it('rejects duplicate names even with escaped keys but permits them in disjoint scopes', () => {
  expect(() => readDocument('{"providers":[{}],"\\u0070roviders":[]}')).toThrow('Duplicate');
  expect(() => readDocument('{"risk":{"enabled":true,"enabled":false}}')).toThrow('Duplicate');
  expect(readDocument('[{"scope":{}},{"scope":{}}]')).toEqual([{ scope: {} }, { scope: {} }]);
});

it('does not disclose document content in syntax errors or normalize unsafe numbers to null', () => {
  expect(() => readDocument('{"api_key":"do-not-echo" malformed}')).toThrow(
    /^Invalid JSON\. Check commas, quotes and closing brackets\.$/,
  );
  expect(() => readDocument('{"n":1e1000}')).toThrow('cannot be represented safely');
});

it('requires valid Unicode for both property names and values without breaking surrogate pairs', () => {
  expect(() => readDocument('{"\\uD800":"x"}')).toThrow('Invalid Unicode');
  expect(() => readDocument('{"scope":["a\\uDC00b"]}')).toThrow('Invalid Unicode');
  expect(readDocument('{"\\uD83C\\uDF10":"世界"}')).toEqual({ '🌐': '世界' });
});

it('never silently rounds a typed JSON control or nested strategy number', () => {
  for (const literal of [
    '1e-400',
    '-1e-400',
    '1.0000000000000001',
    '9007199254740991.1',
    '-0.1234567890123456789',
    '1e9999',
    '2e-324',
  ]) {
    expect(() => readDocument('{"risk":{"priceBandPercent":' + literal + '}}')).toThrow(
      'cannot be represented safely',
    );
    expect(() => readDocument('{"settings":[' + literal + ']}')).toThrow(
      'cannot be represented safely',
    );
  }
  expect(
    readDocument('{"a":[0.00000e-12,1.230000e-19,3.0,5e-324,"1e-400","9007199254740993"]}'),
  ).toEqual({ a: [0, 1.23e-19, 3, 5e-324, '1e-400', '9007199254740993'] });
});

it('audits nested original tokens without interpreting quoted data as syntax', () => {
  const text = 'line 1\n]"scope":{},\\"secret\\":1e-400\\🚀';
  const json = JSON.stringify([
    { label: text, '': 0 },
    { label: text, '': { keys: [-1.2e-7, null] } },
  ]);
  expect(readDocument(json)).toEqual(JSON.parse(json));
  expect(() => readDocument('{\n "x":' + JSON.stringify(text) + ',\n "\\u0078" \r\n : 1}')).toThrow(
    'Duplicate JSON property on line 3.',
  );
  expect(() => readDocument('{"ok":[{"\\u005f_proto__":1}]}')).toThrow('reserved');
  expect(() => readDocument('{"x":"1e-400\\\\","y": {"n": 1.0000000000000001}}')).toThrow(
    'cannot be represented safely',
  );
  expect(() => readDocument('{"x":"1e-400\\\\","y":"\\ud800"}')).toThrow('Invalid Unicode');
});

it('can inspect a long escaped setting without hiding a later duplicate', () => {
  const long = JSON.stringify('\\"{}\n'.repeat(80000));
  expect(() => readDocument('{"note":' + long + ',"note":"other"}')).toThrow('Duplicate');
});
