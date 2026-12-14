// Shared evidence for completed spot runs. The input digest binds all
// original market fields; the curve alone cannot prove what was replayed.
import assert from 'node:assert/strict';
import { checkReplay, inputDigest } from './archive-evidence.mjs';
import { verifyFills } from './execution-evidence.mjs';
import { checkSpot } from './check-spot.mjs';
import { units } from './sample-ledger.mjs';

export async function readHistory(request, window, validate) {
  const { key, from, to } = window;
  assert.match(key, /^(?:okx|binance):SPOT:.+$/);
  for (const t of [from, to]) assert.ok(Number.isSafeInteger(t) && t > 0);
  assert.ok(from < to);
  const rows = [];
  const proof = await checkReplay(request, window, (point, index) => {
    validate(point, index);
    assert.ok(units(point.price) > 0n && units(point.quantity) >= 0n);
    rows.push(point);
  });
  assert.deepEqual(proof.archiveGaps, [], 'Incomplete spot history');
  assert.ok(proof.archived > 0);
  assert.equal(proof.replayed, proof.archived);
  return { rows, proof };
}

export function verifyBacktest(run, { rows: archive, proof }) {
  const {
    header: h,
    instrument: i,
    request: { parameters: p, window },
    result: r,
  } = run;
  assert.equal(run.modelVersion, 'event-book/7');
  assert.equal(h.mode, 'backtest');
  assert.equal(h.state, 'complete');
  assert.ok(
    Number.isSafeInteger(h.started) &&
      h.started > 0 &&
      Number.isSafeInteger(h.finished) &&
      h.finished >= h.started,
  );
  assert.ok([1, 2].includes(run.request.contract), 'Unsupported script contract');
  const selector = run.request.selector;
  assert.ok(typeof selector === 'string' && selector.length > 0);
  // A floating alias is not evidence of its former target. Only compare
  // literal pins; never look up today's registry to infer an old resolution.
  const hash = /^(?:sha256:)?([a-f0-9]{64})$/i;
  const at = selector.indexOf('@');
  const pin = hash.exec(selector.slice(at + 1));
  if (at >= 0) assert.ok(pin, 'Invalid pinned strategy hash');
  if (at >= 0 || !pin) {
    // Registry names use simple lowercase by code point, not word-aware casing.
    const name = selector.split(/[:@]/, 1)[0];
    const normalized = Array.from(name, (c) => (c === '\u0130' ? 'i' : c.toLowerCase())).join('');
    assert.equal(h.strategy, normalized, 'Strategy name differs from selector');
  }
  if (pin) assert.equal(h.hash, 'sha256:' + pin[1].toLowerCase(), 'Strategy hash differs from pin');
  assert.deepEqual(window, proof.window);
  assert.equal(h.key, window.key);
  assert.equal(h.feed, window.feed);
  assert.equal(i.key, h.key);
  assert.equal(i.key, [i.venue, i.segment, i.nativeId].join(':'));
  assert.equal(i.model, 'spot');
  assert.match(h.hash, /^sha256:[0-9a-f]{64}$/);
  assert.deepEqual(run.gaps, []);
  assert.deepEqual(run.references, []);
  assert.ok(!i.expires || window.to <= i.expires, 'Window ends after expiry');
  const closedBars = window.feed === '1m';
  const delay = closedBars ? 60_000 : 0;
  // Replay proves the whole window, including a bar closing at delisting.
  // Only observations available strictly before expiry enter the strategy.
  const rows = closedBars && i.expires === window.to ? archive.slice(0, -1) : archive;
  assert.ok(rows.length, 'No observations before expiry');
  const { record, finish } = inputDigest();
  assert.equal(h.observations, rows.length);
  assert.equal(r.curve.length, rows.length);
  assert.equal(h.first, rows[0].time + delay);
  assert.equal(h.last, rows.at(-1).time + delay);
  assert.ok(h.fills > 0, 'This check requires simulated fills, not just prices');
  assert.equal(h.fills, r.fills.length);
  assert.equal(h.orders, r.orders.length);
  for (const ms of [p.dataLatencyMs, p.orderLatencyMs])
    assert.ok(Number.isSafeInteger(ms) && ms >= 0);

  const points = new Map();
  for (const [index, row] of rows.entries()) {
    record(window.feed, row);
    const point = r.curve[index];
    assert.equal(point.time, row.time + delay, 'Curve sample not at the observation time');
    assert.equal(point.sequence, row.sequence);
    assert.equal(point.price, row.price);
    assert.equal(point.volume, row.quantity);
    points.set(row.sequence, {
      time: point.time,
      sequence: point.sequence,
      price: point.price,
      volume: point.volume,
      side: row.side,
      reset: index === 0,
      available: h.first + p.dataLatencyMs,
      consumed: 0n,
    });
  }
  const inputHash = finish();
  assert.equal(run.inputHash, inputHash, 'Backtest inputs differ from the archive');
  verifyFills(run, points);
  return {
    id: h.id,
    model: run.modelVersion,
    strategy: h.hash,
    contract: run.request.contract,
    window,
    inputHash,
    pages: proof.pages,
    archived: proof.archived,
    ...(closedBars
      ? { bars: rows.length }
      : {
          prints: rows.length,
          firstSequence: rows[0].sequence,
          lastSequence: rows.at(-1).sequence,
          origins: [...new Set(rows.map((p) => p.origin))],
        }),
    orders: h.orders,
    fills: h.fills,
    spot: checkSpot(run),
  };
}

export async function checkSavedBacktest(request, id, readInput) {
  assert.match(id, /^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/i);
  const run = await request('/simulations/' + id);
  assert.equal(run.header.id, id);
  assert.equal(run.header.mode, 'backtest');
  assert.equal(run.header.state, 'complete');
  return verifyBacktest(run, await readInput(request, run.request.window));
}
