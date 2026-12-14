// Track both assets as integers. Neither the published average price nor
// the reported realized P&L is a cost input for the current model.
import assert from 'node:assert/strict';
import { nearest, scale, units } from './sample-ledger.mjs';
import { acceptanceQuotes, firstAtOrAfter, takerPrice } from './execution-evidence.mjs';

// A consistent cash total can still hide a premature release. Reconstruct
// all active reservations in receipt order, not just the order being filled.
// Use the cash ledger's exact denominator, not its rounded display fields.
function checkHolds(
  { result: r, instrument: i, request: { parameters: p } },
  afterFill,
  denominator,
) {
  const orders = new Map(r.orders.map((o) => [o.id, o]));
  const open = new Map();
  const quote = (amount) => nearest(amount, denominator);
  let cash = units(p.cash) * denominator,
    frozen = 0n,
    uncertain = 0n,
    held = 0n,
    unverified = 0;

  function reservation(o) {
    const left = units(o.quantity);
    if (o.side === 'SELL') return { left, locked: 0n, extra: 0n };
    assert.equal(o.side, 'BUY');
    const factor = left * (denominator / scale);
    if (o.type !== 'MARKET') return { left, locked: factor * units(o.price), extra: 0n };

    const { start, end } = acceptanceQuotes(r.curve, o, p);
    const cost = i.venue === 'okx' ? (factor * 105n) / 100n : factor;
    const reserve = (n) => cost * takerPrice(units(r.curve[n].price), true, i, p);
    let low = reserve(start),
      high = low;
    for (let n = start + 1; n < end; n++) {
      const amount = reserve(n);
      if (amount < low) low = amount;
      if (amount > high) high = amount;
    }
    return { left, locked: low, extra: high - low };
  }
  for (const { kind, orderId, fillId, balance } of r.account) {
    const o = orders.get(orderId);
    const fill = afterFill.get(fillId);
    if (fill) cash = fill.cash;
    const hold = open.get(orderId);
    if (kind === 'ACK') {
      assert.ok(o && !hold);
      const accepted = reservation(o);
      open.set(orderId, accepted);
      if (o.side === 'SELL') held += accepted.left;
      frozen += accepted.locked;
      uncertain += accepted.extra;
    } else if (hold && kind !== 'CANCEL_REJECTED') {
      // An IOC partial fill frees the entire remainder at the fill, not
      // at its subsequent cancellation notice. Only GTC retains a hold.
      if (kind === 'PARTIAL' && o.tif === 'GTC') {
        const part = nearest(hold.locked * fill.size, hold.left * denominator) * denominator;
        const released = part < hold.locked ? part : hold.locked;
        if (o.side === 'SELL') held -= fill.size;
        frozen -= released;
        hold.locked -= released;
        hold.left -= fill.size;
      } else {
        if (o.side === 'SELL') held -= hold.left;
        frozen -= hold.locked;
        uncertain -= hold.extra;
        open.delete(orderId);
      }
    }
    assert.equal(units(balance.heldUnits), held, 'Spot held units');
    if (uncertain) {
      // Bound the tie; do not call a value inside this interval verified.
      const blocked = units(balance.frozen),
        free = units(balance.free);
      assert.ok(
        blocked >= quote(frozen) && blocked <= quote(frozen + uncertain),
        'Spot frozen outside possible holds',
      );
      assert.ok(
        free >= quote(cash - frozen - uncertain) && free <= quote(cash - frozen),
        'Spot available outside possible holds',
      );
      unverified++;
    } else {
      assert.equal(units(balance.frozen), quote(frozen), 'Spot frozen quote');
      assert.equal(units(balance.free), quote(cash - frozen), 'Spot available quote');
    }
  }
  assert.equal(open.size, 0, 'Outstanding spot holds at session end');
  return { checked: r.account.length - unverified, unverified };
}

export function checkSpot(run) {
  const {
    result: r,
    header: h,
    request: { parameters: p },
    instrument: i,
  } = run;
  assert.equal(i.model, 'spot');
  assert.ok(i.base && i.quote);
  assert.equal(h.currency, i.quote);
  assert.equal(r.currency, i.quote);
  const baseDen = 10000n * scale,
    quoteDen = scale * baseDen;
  const quote = (value) => nearest(value, quoteDen);
  let cash = units(p.cash) * quoteDen,
    position = units(p.base) * baseDen,
    fees = 0n;
  const accumulated = run.modelVersion === 'event-book/7';
  // A quotient on a partial sale is rounded to 72 places. The remaining
  // cost, like cash, is held in units of 1 / (scale * quoteDen).
  const costUnit = (scale * quoteDen) / 10n ** 72n;
  let basis = position * units(r.curve[0].price);
  const initial = cash + basis;
  assert.equal(units(r.initialEquity), quote(initial));
  let peak = initial,
    maxDraw = 0n,
    matched = 0;
  // Earlier reports used a different cost convention. Keep their cashflow
  // and consistency checks separate from the event-book/7 attribution.
  let legacyRealized = 0n;
  const byOrder = new Map(),
    afterFill = new Map();
  // Two independently rounded components can differ by one last unit
  // from their rounded total. Do not accumulate that tolerance across fills.
  function sameSum(a, b, total) {
    const error = units(a) + units(b) - units(total);
    assert.ok(error >= -1n && error <= 1n, 'Rounded balance components do not add up');
  }
  function wallet(b) {
    for (const field of ['margin', 'maintenance', 'funding'])
      assert.equal(units(b[field]), 0n, field);
    for (const field of ['free', 'frozen', 'heldUnits']) assert.ok(units(b[field]) >= 0n, field);
    assert.ok(units(b.heldUnits) <= units(b.position));
    sameSum(b.free, b.frozen, b.cash);
    sameSum(b.realized, b.unrealized, b.pnl);
    sameSum(r.initialEquity, b.pnl, b.equity);
  }
  // A new mark can change equity but cannot release a reservation or
  // move either asset. Tie the last receipt to the terminal wallet.
  let previous = { cash: p.cash, position: p.base, fees: '0', realized: '0' };
  for (const m of r.account) {
    wallet(m.balance);
    if (!m.fillId) {
      for (const field of ['cash', 'position', 'fees', 'realized'])
        assert.equal(
          units(m.balance[field]),
          units(previous[field]),
          'Unexpected non-fill movement: ' + field,
        );
    }
    previous = m.balance;
  }
  for (const field of ['cash', 'position', 'fees', 'realized', 'free', 'frozen', 'heldUnits'])
    assert.equal(
      units(previous[field]),
      units(r.balance[field]),
      'Final release mismatch: ' + field,
    );
  function check(row, price) {
    assert.equal(units(row.funding), 0n);
    const realized = accumulated ? quote(cash + basis - initial) : legacyRealized;
    assert.equal(units(row.realized), realized, 'Spot realized P&L');
    if (accumulated && 'unrealized' in row)
      assert.equal(units(row.unrealized), quote(position * price - basis), 'Spot unrealized P&L');
    const equity = cash + position * price;
    assert.equal(units(row.position), nearest(position, baseDen), 'Spot position');
    assert.equal(units(row.equity), quote(equity), 'Spot equity');
    assert.equal(units(row.pnl), quote(equity - initial), 'Spot net P&L');
    assert.equal(units(row.fees), quote(fees), 'Spot fees in quote');
    return equity;
  }
  // Non-fill movements have a time but no trade sequence. Where two
  // valuations could share that time, check the wallet identities above
  // but do not claim to know which price the movement used.
  let receipt = 0,
    checkedMarks = 0,
    unverifiedMarks = 0;
  function nextFill() {
    while (receipt < r.account.length) {
      const row = r.account[receipt++];
      if (row.fillId) return row;
      if (!accumulated) continue;
      assert.ok(Number.isSafeInteger(row.time) && row.time >= r.curve[0].time);
      const lo = firstAtOrAfter(r.curve, row.time);
      if (r.curve[lo]?.time === row.time || row.reason === 'data_gap') {
        unverifiedMarks++;
        continue;
      }
      check(row.balance, units(r.curve[lo - 1].price));
      checkedMarks++;
    }
  }
  for (const point of r.curve) {
    assert.equal(point.kind, 'market');
    assert.equal(point.price, point.mark);
    const mark = units(point.price);
    while (matched < r.fills.length && r.fills[matched].sequence === point.sequence) {
      const f = r.fills[matched],
        b = nextFill().balance,
        size = units(f.quantity),
        price = units(f.price);
      const rate = units(f.liquidity === 'maker' ? p.makerBps : p.takerBps);
      const buy = f.side === 'BUY';
      const cost = size * price,
        fee = cost * rate;
      assert.equal(f.feeAsset, buy ? i.base : i.quote);
      assert.equal(units(f.fee), buy ? nearest(size * rate, baseDen) : quote(fee));
      fees += fee;
      const quantity = size * (buy ? baseDen - rate : baseDen);
      if (accumulated) {
        byOrder.set(f.orderId, (byOrder.get(f.orderId) ?? 0n) + cost);
        if (buy)
          basis += quantity * price; // Only the net units enter the wallet.
        else {
          assert.ok(quantity <= position, 'Sale exceeds inventory');
          basis -=
            quantity === position
              ? basis
              : nearest(basis * quantity, position * costUnit) * costUnit;
        }
      } else legacyRealized = units(b.realized);
      position += buy ? quantity : -quantity;
      cash += buy ? -cost * baseDen : cost * baseDen - fee;
      if (accumulated) afterFill.set(f.id, { size, cash });
      assert.ok(position >= 0n && cash >= 0n);
      assert.equal(units(b.cash), quote(cash));
      check(b, mark);
      matched++;
    }
    const equity = check(point, mark);
    if (equity > peak) peak = equity;
    const draw = nearest((peak - equity) * 100n * scale, peak);
    assert.equal(units(point.drawdownPct), draw);
    if (draw > maxDraw) maxDraw = draw;
  }
  assert.equal(matched, r.fills.length);
  assert.equal(nextFill(), undefined);
  for (const order of r.orders) {
    // The total filled quantity was separately verified against individual fills.
    const value = byOrder.get(order.id);
    if (value !== undefined)
      assert.equal(units(order.average), nearest(value, units(order.filled)), 'Spot order average');
  }
  assert.equal(units(r.maxDrawdownPct), maxDraw);
  assert.equal(r.maxDrawdownPct, h.maxDrawdownPct);
  const b = r.balance;
  wallet(b);
  check(b, units(r.curve.at(-1).price));
  assert.equal(units(b.cash), quote(cash));
  assert.equal(b.free, b.cash);
  for (const field of ['heldUnits', 'frozen']) assert.equal(units(b[field]), 0n);
  assert.equal(b.equity, h.equity);
  assert.equal(b.pnl, h.pnl);
  return {
    quote: i.quote,
    base: i.base,
    fees: b.fees,
    cash: b.cash,
    position: b.position,
    equity: h.equity,
    netPnl: h.pnl,
    realized: b.realized,
    unrealized: b.unrealized,
    costBasis: accumulated ? 'recomputed' : 'not-checked',
    ...(accumulated
      ? {
          nonFillMarks: { checked: checkedMarks, unverified: unverifiedMarks },
          holds: checkHolds(run, afterFill, quoteDen),
        }
      : {}),
    maxDrawdownPct: h.maxDrawdownPct,
  };
}
