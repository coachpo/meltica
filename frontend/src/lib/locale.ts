import { singular } from './messages/english';
import { zh, type Message } from './messages';

export type Locale = 'en' | 'zh-CN';
export const languageCookie = 'meltica-language';

export function preferredLanguage(saved?: string, accept?: string | null): Locale {
  if (saved === 'zh-CN' || saved === 'en') return saved;
  const ranked = (accept ?? '')
    .split(',')
    .map((part) => {
      const [language, quality] = part.trim().toLowerCase().split(';');
      return { language, weight: quality ? Number(quality.trim().replace(/^q=/, '')) : 1 };
    })
    .filter((p) => p.weight > 0)
    .sort((a, b) => b.weight - a.weight);
  for (const { language } of ranked) {
    if (/^zh(?:-cn|-hans(?:-cn)?|-sg)?$/.test(language)) return 'zh-CN';
    if (/^en(?:-|$)/.test(language)) return 'en';
  }
  return 'en';
}

type Variables = Record<string, string | number>;
export function presentation(locale: Locale) {
  const name = locale === 'en' ? 'en-US' : locale;
  const integers = new Intl.NumberFormat(name, { maximumFractionDigits: 0 });
  const numberFormat = new Intl.NumberFormat(name, { maximumSignificantDigits: 21 });
  const moment = new Intl.DateTimeFormat(name, {
    timeZone: 'UTC',
    year: 'numeric',
    month: 'short',
    day: 'numeric',
  });
  const time = new Intl.DateTimeFormat(name, {
    timeZone: 'UTC',
    hourCycle: 'h23',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
  const compact = new Intl.DateTimeFormat(name, {
    timeZone: 'UTC',
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  });
  const collator = new Intl.Collator(name, { numeric: true, sensitivity: 'base' });

  function t(key: Message, variables?: Variables): string {
    if (!variables) return locale === 'zh-CN' ? zh[key] : key;
    const one = singular[key];
    const pattern = locale === 'zh-CN' ? zh[key] : one && variables[one[0]] === 1 ? one[1] : key;
    return pattern.replace(/\{(\w+)\}/g, (token, k: string) => {
      const value = variables[k];
      return typeof value === 'number' ? numberFormat.format(value) : (value ?? token);
    });
  }
  // Use only for catalog labels, built-in metadata and validation messages.
  // Identifiers, logs, strategy source and operator content must stay literal.
  function label(input: string): string {
    return Object.hasOwn(zh, input) ? t(input as Message) : input;
  }
  // Preserve every exchange decimal digit, including trailing zeros. Both
  // supported locales use a dot as decimal separator; never coerce via Number.
  function amount(input?: number | string | null) {
    if (input == null || input === '') return t('Not reported');
    if (typeof input === 'number')
      return Number.isFinite(input) ? numberFormat.format(input) : t('Not reported');
    const match = /^([+-]?)(\d+)(\.\d+)?$/.exec(input);
    if (!match) return input;
    return match[1] + integers.format(BigInt(match[2])) + (match[3] ?? '');
  }
  // Summary only. Full exchange digits remain available in the ledger.
  function summary(raw: string, max = 14) {
    const exact = amount(raw);
    if (exact.length <= max) return exact;
    const n = Number(raw);
    if (!Number.isFinite(n) || (n === 0 && /[1-9]/.test(raw.split(/[eE]/)[0]))) return exact;
    for (const notation of ['standard', 'scientific'] as const) {
      const precisions = notation === 'scientific' ? [9, 7, 5, 4, 3] : [9, 7, 5];
      for (const digits of precisions) {
        const short = new Intl.NumberFormat(name, {
          maximumSignificantDigits: digits,
          notation,
        }).format(n);
        if (short.length < max) return '≈' + short;
      }
    }
    return exact;
  }
  function date(value: Date | number, mode: 'full' | 'short' | 'time' | 'date' = 'full') {
    if (mode === 'short') return compact.format(value);
    if (mode === 'time') return time.format(value);
    if (mode === 'date') return moment.format(value);
    const ms = (typeof value === 'number' ? value : value.getTime()) % 1000;
    return (
      moment.format(value) +
      ' ' +
      time.format(value) +
      '.' +
      String((ms + 1000) % 1000).padStart(3, '0') +
      ' UTC'
    );
  }
  function gatewayReason(input: string): string | undefined {
    if (Object.hasOwn(zh, input)) return label(input);
    const owner = /^strategy (".+") belongs to ([\s\S]+)$/.exec(input);
    if (owner)
      return t('strategy {name} belongs to {publisher}', { name: owner[1], publisher: owner[2] });
    const single = /^strategy (.+) does not support cross-provider feeds$/.exec(input);
    if (single)
      return t('strategy {name} does not support cross-provider feeds', { name: single[1] });
    const initial = /^include the source latest when first registering (.+)$/.exec(input);
    if (initial)
      return t('include the source latest when first registering {name}', { name: initial[1] });
    const invalid =
      /^The gateway returned incomplete or unexpected data at (.+)\. Check the API version and retry\.$/.exec(
        input,
      );
    if (invalid)
      return t(
        'The gateway returned incomplete or unexpected data at {path}. Check the API version and retry.',
        { path: invalid[1] },
      );
    const stamp = (digits: string) => date(Number(digits));
    const status = /^Request failed with status (\d{3})$/.exec(input);
    if (status) return t('Request failed with status {status}', { status: status[1] });
    const unsaved = /^could not save simulation ([\da-f-]+)$/.exec(input);
    if (unsaved) return t('could not save simulation {id}', { id: unsaved[1] });
    const job = /^job ([\da-f-]+) is already active for this series$/.exec(input);
    if (job) return t('job {id} is already active for this series', { id: job[1] });
    const download = /^download (\w+)$/.exec(input);
    if (download) return t('download {feed}', { feed: download[1] });
    const read = /^read (1m|mark1m|trades|aggTrades|funding|delivery)$/.exec(input);
    if (read) return t('read {feed}', { feed: read[1] });
    const gap = /^archive contains unverified (\w+) intervals; backfill before running$/.exec(
      input,
    );
    if (gap)
      return t('archive contains unverified {feed} intervals; backfill before running', {
        feed: gap[1],
      });
    const count = /^more than (\d{1,9}) observations: narrow the time range$/.exec(input);
    if (count)
      return t('more than {count} observations: narrow the time range', {
        count: Number(count[1]),
      });
    const mark = /^missing completed mark at (\d{1,15})$/.exec(input);
    if (mark) return t('missing completed mark at {time}', { time: stamp(mark[1]) });
    const suspended = /^unconfirmed (\w+) at (\d{1,15}); simulation suspended$/.exec(input);
    if (suspended)
      return t('unconfirmed {feed} at {time}; simulation suspended', {
        time: stamp(suspended[2]),
        feed: suspended[1],
      });
    const setting = /^required setting (.+) missing$/.exec(input);
    if (setting) return t('required setting {key} missing', { key: setting[1] });
    const at = /^simulation at (\d{1,15})$/.exec(input);
    if (at) return t('simulation at {time}', { time: stamp(at[1]) });
  }

  // A colon may be part of a complete reason or a caller's identifier.
  // Peel off only known gateway contexts and leave opaque details intact.
  function problem(message: string): string {
    if (locale === 'en') return message;
    const context: string[] = [];
    let detail = message;
    while (true) {
      const reason = gatewayReason(detail);
      if (reason !== undefined) return [...context, reason].join('：');
      const at = detail.indexOf(': ');
      if (at < 0) break;
      const prefix = detail.slice(0, at);
      const label = gatewayReason(prefix);
      if (label === undefined) break;
      context.push(label);
      detail = detail.slice(at + 2);
      if (prefix === 'strategy callback') break;
    }
    if (context.length) return [...context, detail].join('：');
    if (/[\u4e00-\u9fff]/.test(message)) return message;
    return t('Gateway details: {detail}', { detail: message });
  }
  return { locale, t, label, problem, amount, summary, date, collator };
}

export type Presentation = ReturnType<typeof presentation>;
export type { Message };
