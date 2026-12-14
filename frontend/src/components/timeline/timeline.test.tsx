import { fireEvent, render, screen, within, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { Timeline } from './timeline';
import type { Point } from './projection';

beforeEach(() => {
  Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', {
    value: vi.fn(),
    configurable: true,
  });
});
afterEach(() => {
  Reflect.deleteProperty(HTMLElement.prototype, 'scrollIntoView');
});

function tick(time: number, sequence: string, price: string): Point {
  return { time, sequence, price, kind: 'market' };
}
const first = tick(1000, '0', '21');
const selected = tick(3000, '3', '57');
const last = tick(4000, '4', '81');
const earlier = tick(2000, '1', '24');
const tied = tick(3000, '2', '40');
function chart(points: Point[], source: 'backtest' | 'archive' = 'backtest') {
  return (
    <Timeline
      source={source}
      title="Local data"
      timeBase="UTC"
      points={points}
      gaps={[]}
      series={[{ metric: 'price', label: 'Price', unit: 'USDT' }]}
    />
  );
}

it('keeps entered UTC boundaries and the selected event across inserted, tied and removed records', async () => {
  const { rerender } = render(chart([first, selected, last]));
  fireEvent.click(screen.getByText('Chart range'));
  const start = await screen.findByRole('group', { name: 'Start · inclusive' });
  const end = screen.getByRole('group', { name: 'End · exclusive' });
  fireEvent.change(within(start).getByLabelText(/Time/), { target: { value: '00:00:03' } });
  fireEvent.change(within(end).getByLabelText(/Time/), { target: { value: '00:00:05' } });
  fireEvent.click(screen.getByRole('button', { name: 'Apply range' }));
  const slider = screen.getByRole('slider');
  await waitFor(() => expect(slider).toHaveFocus());
  expect(slider).toHaveAttribute('aria-valuetext', expect.stringContaining('Price 57 USDT'));
  rerender(chart([first, earlier, tied, selected, last]));
  expect(slider).toHaveAttribute('min', '2');
  expect(slider).toHaveAttribute('max', '4');
  expect(slider).toHaveValue('3');
  expect(slider).toHaveAttribute('aria-valuetext', expect.stringContaining('Price 57 USDT'));
  rerender(chart([first, earlier, tied, last]));
  expect(screen.getByRole('status')).toHaveTextContent('The selected event is no longer loaded');
  expect(slider).toHaveValue('3');
  rerender(chart([first, earlier]));
  expect(screen.getByRole('status')).toHaveTextContent('The selected interval is no longer loaded');
  expect(slider).toHaveAttribute('min', '0');
  expect(slider).toHaveAttribute('max', '1');
});

it('anchors an index zoom to actual events rather than the previous page offsets', () => {
  const { rerender } = render(chart([first, selected, last, tick(5000, '5', '99')]));
  const slider = screen.getByRole('slider');
  fireEvent.change(slider, { target: { value: '2' } });
  fireEvent.click(screen.getByRole('button', { name: 'Zoom in' }));
  expect(slider).toHaveAttribute('min', '1');
  expect(slider).toHaveAttribute('max', '2');
  rerender(chart([first, earlier, selected, last, tick(5000, '5', '99')]));
  expect(slider).toHaveAttribute('min', '2');
  expect(slider).toHaveAttribute('max', '3');
  expect(slider).toHaveAttribute('aria-valuetext', expect.stringContaining('Price 81 USDT'));
});

it('announces funding settlement on a wallet curve and the rate on an archive series', () => {
  const rows = [
    { ...first, kind: 'funding' },
    { ...last, kind: 'funding' },
  ];
  const { rerender } = render(chart(rows));
  expect(screen.getByText('Funding settlement · 4')).toBeVisible();
  expect(screen.getByRole('slider')).toHaveAttribute(
    'aria-valuetext',
    expect.stringContaining('Funding settlement'),
  );
  rerender(chart(rows, 'archive'));
  expect(screen.getByText('Funding rates · 4')).toBeVisible();
  expect(screen.getByRole('slider')).toHaveAttribute(
    'aria-valuetext',
    expect.stringContaining('Funding rates'),
  );
});

it.each([
  { name: 'inside', from: 2000, to: 4000, min: '1', max: '2' },
  { name: 'outside', from: 1000, to: 3000, min: '0', max: '3' },
])(
  'locates an explicit fill $name a restored window and retains the other series',
  ({ from, to, min, max }) => {
    const points = [first, earlier, selected, last];
    render(
      <Timeline
        source="backtest"
        title="Execution"
        timeBase="UTC"
        points={points}
        gaps={[]}
        fills={[
          {
            id: 'p1',
            orderId: '1',
            fee: '0',
            feeAsset: 'USDT',
            side: 'BUY',
            quantity: '1',
            price: '56',
            time: 3000,
            sequence: '3',
            liquidity: 'maker',
          },
        ]}
        series={[
          { metric: 'price', label: 'Price', unit: 'USDT' },
          { metric: 'volume', label: 'Volume', unit: 'X' },
          { metric: 'equity', label: 'Equity', unit: 'USDT' },
        ]}
        initial={{
          selection: { from, to },
          focus: earlier,
          shown: new Set(['equity']),
          showFills: false,
        }}
        inspectOnOpen="p1"
      />,
    );
    const slider = screen.getByRole('slider');
    expect(slider).toHaveFocus();
    expect(slider).toHaveAttribute('min', min);
    expect(slider).toHaveAttribute('max', max);
    expect(slider).toHaveValue('2');
    expect(slider).toHaveAttribute('aria-valuetext', expect.stringContaining('p1'));
    expect(screen.getByRole('group', { name: 'Fills at event' })).toHaveTextContent(
      '1 X @ 56 USDT',
    );
    fireEvent.click(screen.getByText('Visible series'));
    for (const name of ['Price', 'Equity', 'Fill markers'])
      expect(screen.getByRole('checkbox', { name })).toBeChecked();
    expect(screen.getByRole('checkbox', { name: 'Volume' })).not.toBeChecked();
  },
);

it('labels exact trade prices, including a fill outside the market range, and follows visible series', () => {
  const { container } = render(
    <Timeline
      source="paper"
      title="Paper trades"
      timeBase="UTC"
      points={[tick(1000, '0', '48045.76'), tick(2000, '1', '48049.98')]}
      gaps={[]}
      series={[{ metric: 'price', label: 'Price', unit: 'USDT' }]}
      fills={[
        {
          id: 'p1',
          orderId: '1',
          time: 1000,
          sequence: '0',
          side: 'BUY',
          price: '48055.37',
          quantity: '0.002',
          feeAsset: 'BTC',
          fee: '0.0000004',
          liquidity: 'taker',
        },
      ]}
    />,
  );
  const ticks = () => [...container.querySelectorAll('.plot-y span')].map((e) => e.textContent);
  expect(ticks()).toEqual(['48,055.37', '48,045.76']);
  fireEvent.click(screen.getByText('Axis bounds'));
  const table = screen.getByRole('table', { name: 'Exact axis bounds' });
  expect(within(table).getByRole('rowheader', { name: /Price · USDT/ })).toBeVisible();
  expect(within(table).getByText('48,055.37')).toBeVisible();
  fireEvent.click(screen.getByText('Visible series'));
  fireEvent.click(screen.getByRole('checkbox', { name: 'Fill markers' }));
  expect(ticks()).toEqual(['48,049.98', '48,045.76']);
  expect(within(table).queryByText('48,055.37')).toBeNull();
  expect(within(table).getByText('48,049.98')).toBeVisible();
});

it('flags approximate inverted drawdown ticks and exposes their exact scale in a table', () => {
  const value = '6.614996301387308316194169';
  const { container } = render(
    <Timeline
      source="backtest"
      title="Risk"
      timeBase="UTC"
      points={[
        { ...first, drawdownPct: '0' },
        { ...last, drawdownPct: value },
      ]}
      gaps={[]}
      series={[{ metric: 'drawdownPct', label: 'Drawdown', unit: '%' }]}
    />,
  );
  const ticks = container.querySelectorAll('.plot-y span');
  expect(ticks[0]).toHaveTextContent(/^0$/);
  expect(ticks[1]).toHaveTextContent(/^≈6\./);
  expect(screen.getByRole('slider')).toHaveAttribute(
    'aria-valuetext',
    expect.stringContaining(value),
  );
  fireEvent.click(screen.getByText('Axis bounds'));
  const row = within(screen.getByRole('table')).getByRole('row', { name: /Drawdown · %/ });
  const cells = within(row).getAllByRole('cell');
  expect(cells[0]).toHaveAccessibleName('0');
  expect(cells[1]).toHaveAccessibleName(value);
});

it('keeps near-equal endpoints distinct even when only one needs shortening', () => {
  const { container, rerender } = render(
    chart([tick(1, '1', '1000'), tick(2, '2', '1000.00000000000000001')]),
  );
  expect(screen.getByText('Axis relative to 1,000')).toBeVisible();
  const ticks = () => [...container.querySelectorAll('.plot-y span')].map((e) => e.textContent!);
  expect(ticks()[0]).toMatch(/1E-17/);
  expect(ticks()[1]).toBe('0');
  fireEvent.click(screen.getByText('Axis bounds'));
  expect(within(screen.getByRole('table')).getByText('1,000.00000000000000001')).toBeVisible();
  rerender(chart([tick(1, '1', '-0.000000000000000002345678'), tick(2, '2', '0')]));
  expect(ticks()[1]).toMatch(/^≈-.*E-18/);
  expect(ticks()[1].length).toBeLessThanOrEqual(10);
  rerender(chart([first]));
  expect(screen.queryByText('Axis bounds')).toBeNull();
});

it('keeps millisecond labels distinct without dropping trades sharing the last millisecond', () => {
  const start = Date.UTC(2026, 11, 12, 3, 12, 17, 950);
  const a = tick(start, '35', '47405.94');
  const trades = [a, ...['36', '37', '38', '39', '40'].map((id) => tick(start + 1, id, '47406.7'))];
  const { container, rerender } = render(chart(trades, 'archive'));
  const axis = () => [...container.querySelectorAll('.plot-time > *')].map((x) => x.textContent);
  expect(axis()).toEqual(['03:12:17.950', '03:12:17.951']);
  const cursor = screen.getByRole('slider');
  expect(cursor).toHaveAttribute('max', '5');
  for (const [k, p] of trades.entries()) {
    fireEvent.change(cursor, { target: { value: String(k) } });
    expect(cursor).toHaveAttribute(
      'aria-valuetext',
      expect.stringContaining(' · ' + p.sequence + ' · '),
    );
  }
  rerender(chart([...trades, tick(start + 2, '41', '47407')], 'archive'));
  expect(axis()).toEqual(['03:12:17.950', '03:12:17.951', '03:12:17.952']);
  rerender(chart([...trades, tick(start + 3, '41', '47407')], 'archive'));
  expect(axis()).toEqual(['03:12:17.950', '03:12:17.953']);
});

it('disambiguates abbreviated UTC endpoints that would show the same clock reading', () => {
  const start = Date.UTC(2026, 11, 12, 3, 12, 17, 950);
  const { container } = render(
    chart([tick(start, '1', '2'), tick(start + 86400000 - 1, '2', '3')]),
  );
  const labels = [...container.querySelectorAll('.plot-time > *')].map((el) => el.textContent);
  expect(labels).toEqual(['Dec 12, 2026 03:12:17.950 UTC', 'Dec 13, 2026 03:12:17.949 UTC']);
});
