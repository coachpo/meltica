// Check order transitions, confirmed fills and shared event liquidity against
// the market observations proven by each run's own clock and data source.
import assert from 'node:assert/strict';
import { sequence } from './archive-evidence.mjs';
import { scale, units } from './sample-ledger.mjs';

function priceStep(terms, target, divisor = 1n) {
  const bands = terms.tickBands;
  if (!bands?.length) return units(terms.tick);
  const band = bands.find(
    (b) => units(b.minPx) * divisor <= target && target < units(b.maxPx) * divisor,
  );
  assert.ok(band, 'Price outside tick bands');
  return units(band.tickSz);
}

// Read in ledger order. Grouping by kind alone would allow an ACK after
// its fill, or a terminal summary with no corresponding release.
function verifyReceipts(r, orders, latency) {
  const byOrder = new Map();
  const rejectedAt = new Map();
  for (const m of r.account) {
    if (m.kind === 'CANCEL_REJECTED') {
      // The book may receive a second cancellation later. The order
      // records only the earliest due time, not each request time.
      const o = orders.get(m.orderId);
      const terminal = byOrder.get(m.orderId)?.at(-1);
      assert.ok(
        o &&
          terminal &&
          terminal.kind === o.state &&
          terminal.time === o.completed &&
          Number.isSafeInteger(o.cancelAt) &&
          o.cancelAt >= o.due &&
          Number.isSafeInteger(m.time) &&
          m.time >= o.completed &&
          m.time >= o.cancelAt &&
          m.time > (rejectedAt.get(m.orderId) ?? 0) &&
          (m.time > o.cancelAt || o.reason !== 'requested') &&
          m.reason === 'already_closed' &&
          m.fillId === undefined,
        'Invalid cancellation rejection',
      );
      rejectedAt.set(m.orderId, m.time);
      continue;
    }
    if (!m.orderId) continue;
    assert.ok(orders.has(m.orderId), 'Unknown order in account');
    const rows = byOrder.get(m.orderId) ?? [];
    rows.push(m);
    byOrder.set(m.orderId, rows);
  }
  for (const o of orders.values()) {
    const rows = byOrder.get(o.id);
    assert.ok(rows?.length, 'Missing order history');
    assert.ok(Number.isSafeInteger(o.sent) && o.sent > 0);
    assert.equal(o.due, o.sent + latency);
    const last = rows.at(-1);
    assert.equal(o.completed, last.time);
    assert.equal(o.state, last.kind);
    assert.equal(o.reason, last.reason);
    assert.ok(Number.isSafeInteger(o.completed) && o.sent <= o.completed);
    if (o.state === 'REJECTED') {
      assert.equal(o.completed, o.due);
      assert.ok(!o.accepted);
    }
    if (o.state === 'EXPIRED') assert.equal(o.completed, o.expireAt);
    if (o.reason === 'requested') assert.equal(o.completed, o.cancelAt);
    if (o.accepted) {
      assert.equal(o.accepted, o.due);
      assert.equal(rows[0].kind, 'ACK');
      assert.equal(rows[0].time, o.accepted);
      assert.equal(rows[0].fillId, undefined);
      assert.ok(rows.length >= 2);
    } else {
      assert.ok(['REJECTED', 'CANCELLED'].includes(o.state));
      assert.equal(rows.length, 1);
    }
    for (let n = o.accepted ? 1 : 0; n < rows.length; n++) {
      const m = rows[n];
      if (n) assert.ok(m.time >= rows[n - 1].time, 'Order ledger went backwards');
      if (n < rows.length - 1) assert.equal(m.kind, 'PARTIAL');
      else assert.ok(['FILLED', 'REJECTED', 'CANCELLED', 'EXPIRED'].includes(m.kind));
      assert.equal(!!m.fillId, m.kind === 'PARTIAL' || m.kind === 'FILLED');
    }
  }
}

function adjusted(tick, buy, bps, terms) {
  const divisor = 10000n * scale;
  const target = tick * (buy ? divisor + bps : divisor - bps);
  const increment = priceStep(terms, target, divisor);
  assert.ok(target > 0n && increment > 0n);
  const step = increment * divisor;
  return ((target + (buy ? step - 1n : 0n)) / step) * increment;
}

export function firstAtOrAfter(ticks, time) {
  let lo = 0,
    hi = ticks.length;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (ticks[mid].time < time) lo = mid + 1;
    else hi = mid;
  }
  return lo;
}

export function takerPrice(tick, buy, terms, p) {
  return adjusted(tick, buy, units(p.halfSpreadBps) + units(p.slippageBps), terms);
}

// The book activates requests before matching a new print. Zero-delay
// requests can also be queued between prints tied at the same millisecond.
// No strategy can submit before the first observation.
export function acceptanceQuotes(ticks, order, p) {
  const at = firstAtOrAfter(ticks, order.due);
  const end = p.orderLatencyMs ? at : firstAtOrAfter(ticks, order.due + 1);
  assert.ok(end > 0, 'Missing acceptance market');
  return { start: Math.max(0, at - 1), end };
}

function verifyEntry(order, fill, ticks, terms, p) {
  const { start, end } = acceptanceQuotes(ticks, order, p);
  const buy = order.side === 'BUY';
  const limit = order.type === 'MARKET' ? undefined : units(order.price);
  const filledAt = sequence(fill.sequence);
  for (let n = start; n < end; n++) {
    // The trigger cannot also supply this fill's liquidity. A later
    // print in the same millisecond cannot justify it either.
    if (sequence(ticks[n].sequence) >= filledAt) break;
    const quote = adjusted(units(ticks[n].price), buy, units(p.halfSpreadBps), terms);
    const crosses = limit === undefined || (buy ? limit >= quote : limit <= quote);
    if (order.type === 'POST_ONLY' && crosses) continue;
    if (order.tif !== 'GTC' && !crosses) continue;
    const taker = crosses && ticks[n + 1]?.sequence === fill.sequence;
    if (fill.liquidity === (taker ? 'taker' : 'maker')) return;
  }
  assert.fail('Liquidity inconsistent with acceptance');
}

function verifyPrice(order, fill, point, terms, p) {
  const price = units(fill.price),
    tick = units(point.price),
    buy = order.side === 'BUY';
  assert.ok(price > 0n);
  assert.equal(order.side, fill.side);
  assert.ok(buy || order.side === 'SELL');
  assert.ok(['GTC', 'IOC', 'FOK'].includes(order.tif));
  if (order.type === 'MARKET') {
    assert.equal(order.tif, 'IOC');
    assert.equal(order.price, undefined);
    assert.notEqual(terms.model, 'longOption');
  } else {
    assert.ok(['LIMIT', 'POST_ONLY'].includes(order.type));
    const limit = units(order.price),
      step = priceStep(terms, limit);
    assert.ok(limit > 0n && step > 0n && limit % step === 0n, 'Limit off tick');
    assert.ok(buy ? price <= limit : price >= limit, 'Execution exceeded the limit');
  }
  if (fill.liquidity === 'maker') {
    assert.equal(order.tif, 'GTC');
    assert.equal(price, units(order.price));
    assert.ok(buy ? tick <= price : tick >= price, 'Passive price was never reached');
    assert.notEqual(point.side, order.side.toLowerCase(), 'Wrong aggressor for this resting order');
    return;
  }
  assert.equal(fill.liquidity, 'taker');
  assert.notEqual(order.type, 'POST_ONLY');
  const rounded = takerPrice(tick, buy, terms, p);
  assert.equal(price, rounded, 'Wrong spread, slippage or tick rounding');
}

export function verifyFills(run, points) {
  const {
    result: r,
    header: h,
    instrument: i,
    request: { parameters: p },
  } = run;
  const orders = new Map(r.orders.map((o) => [o.id, o]));
  assert.equal(orders.size, h.orders);
  const rows = r.account.filter((m) => m.fillId);
  assert.equal(rows.length, h.fills);
  verifyReceipts(r, orders, p.orderLatencyMs);
  const ticks = Array.from(points.values());
  for (const order of orders.values())
    assert.ok(
      order.sent >= ticks[0].available,
      'Order before first market or references available',
    );
  const filled = new Map(),
    ids = new Set(),
    lastFill = new Map();
  const participation = units(p.participationPct),
    lot = units(i.step);
  assert.ok(lot > 0n && participation > 0n && participation <= 100n * scale);
  let prior = -1n;
  for (const [k, f] of r.fills.entries()) {
    assert.ok(f.id && !ids.has(f.id), 'Missing or duplicate fill');
    ids.add(f.id);
    const o = orders.get(f.orderId);
    const point = points.get(f.sequence);
    assert.ok(o && point && point.time === f.time, 'Fill is not bound to a delivered market event');
    const seq = sequence(f.sequence);
    assert.ok(seq >= prior && lastFill.get(o.id) !== seq, 'Out-of-order or repeated execution');
    prior = seq;
    lastFill.set(o.id, seq);
    assert.ok(
      !point.reset && o.sent >= point.available && o.accepted <= f.time && f.time <= o.completed,
      'Fill crosses a suspension or order interval',
    );
    if (o.cancelAt) assert.ok(f.time < o.cancelAt, 'Cannot establish fill before cancellation');
    if (o.expireAt) assert.ok(f.time < o.expireAt, 'Fill after expiry');
    if (i.expires) assert.ok(f.time < i.expires, 'Expired contract');
    const size = units(f.quantity),
      quantity = units(o.quantity);
    assert.ok(size > 0n && size % lot === 0n && quantity % lot === 0n);
    point.consumed += size;
    const available = ((units(point.volume) * participation) / (100n * scale * lot)) * lot;
    assert.ok(point.consumed <= available, 'Shared event liquidity exceeded');
    // A ticket loses its aggressive status after one observation. Never
    // use a later same-millisecond print to justify a second arrival.
    const previous = filled.get(o.id) ?? 0n;
    if (previous) assert.equal(f.liquidity, 'maker', 'Liquidity inconsistent after a partial fill');
    else verifyEntry(o, f, ticks, i, p);
    verifyPrice(o, f, point, i, p);
    const total = previous + size;
    filled.set(o.id, total);
    const m = rows[k];
    assert.equal(m.orderId, o.id);
    assert.equal(m.fillId, f.id);
    assert.equal(m.time, f.time);
    assert.ok(total <= quantity);
    assert.equal(m.kind, total === quantity ? 'FILLED' : 'PARTIAL');
    if (total === quantity) {
      assert.equal(o.completed, f.time);
      assert.equal(o.state, 'FILLED');
    } else {
      assert.notEqual(o.tif, 'FOK');
      if (o.tif === 'IOC') assert.equal(o.completed, f.time);
    }
    if (o.tif !== 'GTC') assert.equal(size, total, 'Multiple fills on immediate order');
  }
  for (const o of orders.values()) {
    const total = filled.get(o.id) ?? 0n;
    assert.equal(units(o.filled), total, 'Order total differs from its fills');
    if (o.state === 'FILLED') assert.ok(total > 0n && total === units(o.quantity));
  }
}
