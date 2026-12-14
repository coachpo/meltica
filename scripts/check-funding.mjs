// Independent arithmetic for the single-fill perpetual acceptance
// scenario. Never infer a rate from the P&L or a mark from the fill price.
import assert from 'node:assert/strict';
import { exact, nearest, reference, scale, units } from './sample-ledger.mjs';

// Only anonymous loopback GETs. The caller supplies a completed report ID,
// not an exchange symbol that might refer to a different contract today.
export async function checkFunding(request, id) {
  assert.match(id, /^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/i);
  const r = await request('/simulations/' + id);
  const {
    header: h,
    instrument: i,
    result: b,
    request: { parameters: p },
  } = r;
  assert.equal(h.id, id);
  assert.ok(h.finished && ['stopped', 'complete'].includes(h.state));
  assert.equal(i.venue, 'okx');
  assert.equal(i.segment, 'SWAP');
  assert.equal(i.key, h.key);
  assert.ok(['linear', 'inverse'].includes(i.contractType));
  const inverse = i.contractType === 'inverse';
  assert.equal(i.settle, inverse ? i.base : i.quote);
  assert.equal(i.faceCurrency, inverse ? i.quote : i.base);
  assert.equal(h.currency, i.settle);
  assert.equal(b.fills.length, 1, 'Use a single-fill scenario');
  assert.equal(r.references.length, 1, 'This check requires one funding assessment');
  const [fill] = b.fills;
  const [rate] = r.references;
  const due = rate.time;
  assert.ok(fill.time < due, 'The position must already be open at assessment');
  assert.equal(fill.feeAsset, i.settle);
  assert.ok(['BUY', 'SELL'].includes(fill.side));
  assert.ok(['maker', 'taker'].includes(fill.liquidity));
  const results = await Promise.allSettled([
    reference(request, i.key, 'funding', due, due + 1),
    reference(request, i.key, 'mark1m', due - 60000, due),
  ]);
  const failures = results.filter((x) => x.status === 'rejected');
  if (failures.length)
    throw new AggregateError(
      failures.map((x) => x.reason),
      failures.map((x) => x.reason.message).join('; '),
    );
  const [source, mark] = results.map((x) => x.value);
  assert.equal(source.origin, 'okx:realizedRate');
  assert.equal(source.price, rate.price);
  assert.equal(source.sequence, rate.sequence);
  assert.equal(mark.origin, 'okx:history-mark-price-candles');
  const quantity = units(fill.quantity) * (fill.side === 'BUY' ? 1n : -1n);
  const size = exact(quantity * units(i.face) * units(i.multiplier), scale ** 2n);
  const bps = units(fill.liquidity === 'maker' ? p.makerBps : p.takerBps);
  // For accumulated-cost ledgers use a common multiple of the three
  // observed prices. This is independent of the engine's working precision.
  // Stored older reports rounded each reciprocal at the reporting scale.
  const accumulated = inverse && r.modelVersion === 'event-book/7';
  const common = accumulated
    ? units(fill.price) * units(mark.price) * units(b.curve.at(-1).mark)
    : 1n;
  const value = (price) => {
    if (!inverse) return exact(size * units(price), scale);
    const convert = accumulated ? exact : nearest;
    return convert(size * scale * common, units(price));
  };
  // Carry fee and rate products over a common denominator until adding
  // them to cash. Preserve exact checks for the linear acceptance inputs.
  const denominator = 10000n * scale;
  const report = (scaled) => (inverse ? nearest : exact)(scaled, denominator * common);
  const entry = value(fill.price);
  const fee = (entry < 0n ? -entry : entry) * bps;
  const flow = -value(mark.price) * units(rate.price) * 10000n;
  const transfer = report(flow);
  assert.equal(units(fill.fee), report(fee));
  assert.equal(units(b.balance.fees), report(fee));
  const events = b.curve.filter((x) => x.kind === 'funding');
  const ledger = b.account.filter((x) => x.kind === 'funding');
  assert.equal(events.length, 1);
  assert.equal(ledger.length, 1);
  assert.equal(events[0].time, due);
  assert.equal(ledger[0].time, due);
  assert.equal(events[0].mark, mark.price);
  assert.equal(units(events[0].position), quantity);
  assert.equal(units(ledger[0].amount), transfer);
  assert.ok(
    b.curve.some(
      (x) => x.kind === 'market' && x.time === fill.time && x.sequence === fill.sequence,
    ),
  );
  assert.ok(b.curve.filter((x) => x.time < due).every((x) => units(x.funding) === 0n));
  const realized = flow - fee;
  const cash = units(p.cash) * denominator * common + realized;
  assert.equal(units(ledger[0].balance.cash), report(cash));
  for (const point of [events[0], b.curve.at(-1)]) {
    assert.equal(units(point.funding), transfer);
    const markPnl = (inverse ? entry - value(point.mark) : value(point.mark) - entry) * denominator;
    assert.equal(units(point.pnl), report(markPnl + realized));
    assert.equal(units(point.equity), report(cash + markPnl));
  }
  assert.equal(units(b.balance.position), quantity);
  assert.equal(units(b.balance.cash), report(cash));
  assert.equal(units(b.balance.realized), report(realized));
  assert.equal(units(b.balance.funding), transfer);
  assert.equal(b.balance.pnl, h.pnl);
  assert.equal(b.balance.equity, h.equity);
  assert.equal(h.pnl, b.curve.at(-1).pnl);
  assert.equal(h.equity, b.curve.at(-1).equity);
  return {
    id,
    contractType: i.contractType,
    key: i.key,
    mode: h.mode,
    model: r.modelVersion,
    strategy: h.hash,
    observations: h.observations,
    interruptions: r.gaps.length,
    fill: fill.id,
    entry: fill.price,
    fee: fill.fee,
    due: new Date(due).toISOString(),
    mark: mark.price,
    realizedRate: rate.price,
    netFunding: b.balance.funding,
    settle: i.settle,
    assessedEquity: events[0].equity,
    finalEquity: h.equity,
    netPnl: h.pnl,
  };
}
