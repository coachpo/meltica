import type { Message } from './index';

// Integer counts only. The noun may refer to a total rather than the
// number of rows on this page.
export const singular: Partial<Record<Message, ['count' | 'total' | 'bytes', string]>> = {
  '{count} fields need attention.': ['count', '{count} field needs attention.'],
  '{count} characters': ['count', '{count} character'],
  '{count} bytes': ['count', '{count} byte'],
  '{count} series · {bytes} bytes with indexes': [
    'bytes',
    '{count} series · {bytes} byte with indexes',
  ],
  '{visible} of {total} providers': ['total', '{visible} of {total} provider'],
  '{visible} of {total} instruments': ['total', '{visible} of {total} instrument'],
  '{count} instruments': ['count', '{count} instrument'],
  '{count} dependent instances': ['count', '{count} dependent instance'],
  '{count} instruments returned.': ['count', '{count} instrument returned.'],
  '{count} matches': ['count', '{count} match'],
  '{count} sources': ['count', '{count} source'],
  '{count} revisions': ['count', '{count} revision'],
  '{count} of {total} modules': ['total', '{count} of {total} module'],
  'Updated {count} instance pins.': ['count', 'Updated {count} instance pin.'],
  '{visible} of {total} instances · {running} running': [
    'total',
    '{visible} of {total} instance · {running} running',
  ],
  '{count} orders awaiting confirmation': ['count', '{count} order awaiting confirmation'],
  '{count} orders are still open or unconfirmed. They stay with their original definition after removal or replacement. No orders will be canceled.':
    [
      'count',
      '{count} order is still open or unconfirmed. It stays with its original definition after removal or replacement. No orders will be canceled.',
    ],
  'Reconcile {count} pending ledger updates.': [
    'count',
    'Reconcile {count} pending ledger update.',
  ],
  '{count} executions · Up to 100 records': ['count', '{count} execution · Up to 100 records'],
  '{count} fills': ['count', '{count} fill'],
  '{count} observations': ['count', '{count} observation'],
  '{visible} of {total} observations': ['total', '{visible} of {total} observation'],
  '{visible} of {total} events including valuations': [
    'total',
    '{visible} of {total} event including valuations',
  ],
  'No corresponding market event for {count} fills. They remain in the ledger.': [
    'count',
    'No corresponding market event for {count} fill. It remains in the ledger.',
  ],
  'Showing {count} of {total} raw messages.': ['total', 'Showing {count} of {total} raw message.'],
};
