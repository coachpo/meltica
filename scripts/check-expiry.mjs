// Check one bought, fully filled OKX coin option held through exercise.
// All inputs are read from the frozen report and its local delivery series.
import assert from 'node:assert/strict';
import { exact, nearest, reference, scale, units } from './sample-ledger.mjs';

const min = (...xs) => xs.reduce((a, b) => (a < b ? a : b));

export async function checkExpiry(request, id) {
  assert.match(id, /^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/i);
  const r = await request('/simulations/' + id);
  const {
    header: h,
    instrument: i,
    result: book,
    request: { parameters: p },
  } = r;
  assert.equal(h.id, id);
  assert.ok(h.finished && ['complete', 'partial'].includes(h.state));
  assert.equal(book.halted, 'settled', 'Final settlement has not been applied');
  assert.equal(i.venue, 'okx');
  assert.equal(i.segment, 'OPTION');
  assert.equal(i.contractType, 'inverse');
  assert.equal(i.model, 'longOption');
  assert.equal(i.key, h.key);
  assert.equal(i.base, i.settle);
  assert.equal(i.faceCurrency, i.settle);
  assert.equal(h.currency, i.settle);
  assert.ok(['C', 'P'].includes(i.option));
  assert.equal(units(p.base), 0n);
  assert.equal(units(book.initialEquity), units(p.cash));
  assert.equal(h.fills, 1, 'Expected one simulated fill');
  assert.equal(book.fills.length, 1);
  assert.equal(book.orders.length, 1, 'Use one order held through expiry');
  assert.equal(r.references.length, 1);
  const [fill] = book.fills,
    [order] = book.orders,
    [final] = r.references;
  assert.equal(order.id, fill.orderId);
  assert.equal(order.state, 'FILLED');
  assert.equal(order.type, 'LIMIT');
  assert.equal(order.side, 'BUY');
  assert.equal(fill.side, order.side);
  assert.equal(fill.feeAsset, i.settle);
  assert.ok(['maker', 'taker'].includes(fill.liquidity));
  assert.ok(units(fill.price) > 0n && units(fill.price) <= units(order.price));
  assert.ok(units(fill.quantity) > 0n);
  assert.equal(units(order.quantity), units(fill.quantity));
  assert.equal(units(order.filled), units(fill.quantity));
  assert.ok(order.due <= fill.time && fill.time < i.expires);
  assert.equal(order.completed, fill.time);
  assert.equal(final.time, i.expires);
  assert.equal(final.sequence, String(i.expires));
  assert.ok(final.received >= i.expires);
  const source = await reference(request, i.key, 'delivery', i.expires, i.expires + 1);
  assert.equal(source.origin, final.origin);
  assert.equal(source.sequence, final.sequence);
  assert.equal(source.price, final.price);
  const index = units(source.price),
    strike = units(i.strike);
  assert.ok(index > 0n && strike > 0n);
  const intrinsic = i.option === 'C' ? index - strike : strike - index;
  const itm = intrinsic > 0n;
  assert.equal(source.origin, itm ? 'okx:exercised' : 'okx:expired_otm');
  const payoff = itm ? nearest(intrinsic * scale, index) : 0n;
  const size = exact(units(fill.quantity) * units(i.face) * units(i.multiplier), scale ** 2n);
  assert.ok(size > 0n);
  // One common denominator until each independent 24-place output. A 7%
  // premium or settlement cap expressed in basis points is 700 × its value.
  const denominator = 10000n * scale;
  const rounded = (value) => nearest(value, denominator);
  const premium = size * units(fill.price) * 10000n;
  const tradeRate = units(fill.liquidity === 'maker' ? p.makerBps : p.takerBps);
  const fee = size * min(tradeRate, units(fill.price) * 700n);
  const deliveryFee =
    new Date(i.expires).getUTCDay() === 5
      ? size * min(2n * scale, units(p.takerBps), payoff * 700n)
      : 0n;
  const net = size * payoff * 10000n - deliveryFee;
  const pnl = net - premium - fee;
  const cash = units(p.cash) * denominator;
  assert.equal(units(fill.fee), rounded(fee));
  const trades = book.account.filter((row) => row.fillId === fill.id);
  assert.equal(trades.length, 1);
  const [purchase] = trades;
  assert.equal(purchase.kind, 'FILLED');
  assert.equal(purchase.time, fill.time);
  assert.equal(purchase.orderId, order.id);
  assert.equal(units(purchase.balance.cash), rounded(cash - premium - fee));
  assert.equal(units(purchase.balance.position), units(fill.quantity));
  const matches = book.curve.filter(
    (e) => e.kind === 'market' && e.time === fill.time && e.sequence === fill.sequence,
  );
  assert.equal(matches.length, 1, 'Fill must map to exactly one market observation');
  assert.equal(units(matches[0].position), units(fill.quantity));
  const settlements = book.account.filter((row) =>
    ['exercise', 'expired_otm', 'expired_flat', 'delivery'].includes(row.kind),
  );
  assert.equal(settlements.length, 1);
  const [change] = settlements;
  assert.equal(change.kind, itm ? 'exercise' : 'expired_otm');
  assert.equal(change.time, i.expires);
  assert.equal(units(change.amount), rounded(net));
  assert.deepEqual(change.balance, book.balance);
  const terminal = book.curve.at(-1);
  assert.equal(terminal.kind, 'settlement');
  assert.equal(terminal.time, i.expires);
  assert.equal(terminal.sequence, final.sequence);
  assert.ok(book.curve.slice(0, -1).every((row) => row.time < i.expires && row.kind === 'market'));
  for (const field of [
    'position',
    'heldUnits',
    'entry',
    'frozen',
    'margin',
    'unrealized',
    'funding',
  ]) {
    assert.equal(units(book.balance[field]), 0n, field);
  }
  assert.equal(units(book.balance.cash), rounded(cash + pnl));
  assert.equal(units(book.balance.free), rounded(cash + pnl));
  for (const point of [book.balance, terminal]) {
    assert.equal(units(point.position), 0n);
    assert.equal(units(point.fees), rounded(fee + deliveryFee));
    assert.equal(units(point.realized), rounded(pnl));
    assert.equal(point.pnl, h.pnl);
    assert.equal(point.equity, h.equity);
  }
  assert.equal(units(h.pnl), rounded(pnl));
  assert.equal(units(h.equity), rounded(cash + pnl));
  return {
    id,
    key: i.key,
    mode: h.mode,
    model: r.modelVersion,
    strategy: h.hash,
    observations: h.observations,
    interruptions: r.gaps.length,
    fill: fill.id,
    sequence: fill.sequence,
    entry: fill.price,
    quantity: fill.quantity,
    fee: fill.fee,
    expiry: new Date(i.expires).toISOString(),
    receivedAfterMs: final.received - i.expires,
    index: final.price,
    outcome: change.kind,
    netSettlement: change.amount,
    settle: i.settle,
    fees: book.balance.fees,
    finalEquity: h.equity,
    netPnl: h.pnl,
  };
}
