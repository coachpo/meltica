import { expect, it } from 'vitest';
import { singular } from './messages/english';
import { resourceLabel } from './display';
import { zh } from './messages';
import { preferredLanguage, presentation } from './locale';

it('respects explicit choices and prioritizes supported browser locales', () => {
  expect(preferredLanguage('en', 'zh-CN')).toBe('en');
  expect(preferredLanguage('zh-CN', 'en-US')).toBe('zh-CN');
  expect(preferredLanguage(undefined, 'en;q=0.1,zh-Hans;q=0.8')).toBe('zh-CN');
  expect(preferredLanguage('invalid', 'fr,zh-CN;q=0')).toBe('en');
});
it('preserves exact balances, zeros and subsecond event time across locales', () => {
  for (const locale of ['en', 'zh-CN'] as const) {
    const { amount, date, t, label } = presentation(locale);
    expect(amount('-123456789012345678.00000000000000000100')).toBe(
      '-123,456,789,012,345,678.00000000000000000100',
    );
    expect(amount(0)).toBe('0');
    expect(amount(null)).toBe(t('Not reported'));
    expect(date(0)).toContain('00:00:00.000 UTC');
    expect(date(80)).toContain(locale === 'en' ? 'Jan 1, 1970' : '1970年1月1日');
    expect(label('BTC-USD-200101-50000-C')).toBe('BTC-USD-200101-50000-C');
  }
});
it('localized messages keep the same formatting arguments', () => {
  const fields = (s: string) => s.match(/\{\w+\}/g)?.sort() ?? [];
  for (const [key, [field, one]] of Object.entries(singular)) {
    expect(fields(one), key).toEqual(fields(key));
    expect(fields(key), key).toContain('{' + field + '}');
  }
  for (const [key, value] of Object.entries(zh)) {
    expect(fields(value), key).toEqual(fields(key));
    expect(value.trim()).not.toBe('');
  }
});

it('localizes structured API and simulation problems without translating record identifiers or raw logs', () => {
  const ui = presentation('zh-CN');
  expect(ui.problem('feed ended: unexpected OKX stream or refused subscription: 60012')).toBe(
    '行情流已结束：OKX 频道不匹配或订阅被拒绝：60012',
  );
  const log = 'archive contains unverified trades intervals; backfill before running';
  expect(ui.problem(log)).toContain('trades');
  expect(ui.problem(log)).toContain('回补');
  expect(ui.label(log)).toBe(log);
  expect(ui.problem('paper capture: could not confirm the paper stream gap in local storage')).toBe(
    '模拟盘录制：无法确认模拟盘行情缺口已在本机记录',
  );
  expect(
    ui.problem(
      'The gateway returned incomplete or unexpected data at result.0.units. Check the API version and retry.',
    ),
  ).toContain('result.0.units');
  expect(
    ui.problem(
      'The gateway returned incomplete or unexpected data at result.0.units. Check the API version and retry.',
    ),
  ).toContain('网关');
  expect(
    ui.problem(
      'start simulation: job 950b5732-cbc6-41f0-81d0-ad2459b4900b is already active for this series',
    ),
  ).toContain('950b5732-cbc6-41f0-81d0-ad2459b4900b');
  expect(ui.problem('unconfirmed mark1m at 1797037200000; simulation suspended')).toContain(
    '2026年12月12日',
  );
  expect(ui.problem('simulation at 990: strategy callback: Trade failed')).toContain(
    'Trade failed',
  );
  expect(presentation('en').problem(log)).toBe(log);
});

it('recognizes complete gateway errors before separating wrapped reasons', () => {
  const ui = presentation('zh-CN');
  expect(ui.problem('strategy instance not found')).toBe('找不到策略实例');
  expect(ui.problem('strategy not found')).toBe('找不到策略');
  expect(ui.problem('adapter not found')).toBe('找不到适配器');
  const scope = 'strategy limit-once does not support cross-provider feeds';
  expect(ui.problem(scope)).toBe('策略 limit-once 当前不支持多个连接，请按连接分别创建实例。');
  expect(presentation('en').problem(scope)).toBe(scope);
  const limit = 'more than 250000 observations: narrow the time range';
  expect(ui.problem(limit)).toBe('行情事件超过 250,000 条，请缩小时间范围');
  expect(ui.problem('book: market data only: execution model unavailable')).toBe(
    '撮合引擎：仅支持行情，没有可用的成交模型',
  );
  expect(ui.problem('required setting desk: east missing')).toBe('缺少必填参数 desk: east');
  expect(ui.problem('paper capture: read mark1m: context deadline exceeded')).toBe(
    '模拟盘录制：读取 mark1m 行情：请求已超时',
  );
  expect(ui.problem('live feed consistency: repair interrupted: feed disconnected: 60012')).toBe(
    '实时行情一致性检查：回补中断：行情流断开：60012',
  );
  expect(ui.label(limit)).toBe(limit);
  expect(presentation('en').problem(limit)).toBe(limit);
});

it('preserves punctuation and literal data after the last known gateway context', () => {
  const ui = presentation('zh-CN');
  expect(ui.problem('strategy callback: Error: desk: BUY')).toBe('策略回调：Error: desk: BUY');
  expect(ui.problem('strategy callback: BUY')).toBe('策略回调：BUY');
  expect(ui.problem('custom gateway: BUY')).toBe('网关详情：custom gateway: BUY');
});

it('inflects English counts using the quantity being described, not the visible subset', () => {
  const { t } = presentation('en');
  expect(t('{visible} of {total} observations', { visible: 1, total: 20 })).toBe(
    '1 of 20 observations',
  );
  expect(t('{visible} of {total} observations', { visible: 1, total: 1 })).toBe(
    '1 of 1 observation',
  );
  expect(t('{visible} of {total} providers', { visible: 0, total: 1 })).toBe('0 of 1 provider');
  expect(t('{count} matches', { count: 0 })).toBe('0 matches');
  expect(t('{count} matches', { count: 1 })).toBe('1 match');
  expect(t('{count} instruments', { count: 1200 })).toBe('1,200 instruments');
  expect(presentation('zh-CN').t('{count} matches', { count: 1 })).toBe('匹配 1 个');
});

it('disambiguates aliases that collapse to the same visible HTML text', () => {
  const labels = [
    'Desk A',
    'Desk  A',
    'Desk\tA',
    'Desk\nA',
    'A, B',
    String.raw`"Desk\u0020\u0020A"`,
  ];
  const rendered = labels.map(resourceLabel);
  expect(rendered[0]).toBe('Desk A');
  expect(new Set(rendered.map((s) => s.replace(/\s+/g, ' '))).size).toBe(labels.length);
  for (let i = 1; i < labels.length; i++) expect(JSON.parse(rendered[i])).toBe(labels[i]);
});

it('never displays a positive control as zero or rounds away a wire digit', () => {
  for (const locale of ['en', 'zh-CN'] as const) {
    const { amount } = presentation(locale);
    expect(amount(1e-19)).toBe('0.0000000000000000001');
    expect(amount(1.2345678901234567e-7)).toBe('0.00000012345678901234566');
    expect(amount(1234.5)).toBe('1,234.5');
  }
});
