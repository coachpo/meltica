// Compare published observations to the first archived WS copy and
// recompute the ordered input digest, including derivative references.
import assert from 'node:assert/strict';
import { reference, units } from './sample-ledger.mjs';
import { scan, inputDigest } from './archive-evidence.mjs';

const minute = 60000;
const closeAt = (time) => Math.floor(time / minute) * minute;

async function references(request, run) {
  const { instrument: i, header: h, result: r } = run;
  const events = [];
  if (i.model === 'future') {
    // The first trade sees the previous minute. Subsequent quiet marks
    // may value the position after the last trade, but never after expiry.
    const last = r.curve.findLast((row) => row.kind !== 'settlement');
    const window = {
      key: h.key,
      feed: 'mark1m',
      from: closeAt(h.first) - minute,
      to: closeAt(last.time),
    };
    const proof = await scan(request, window, (p) => {
      assert.equal(p.time, window.from + events.length * minute);
      assert.equal(p.origin, 'okx:history-mark-price-candles');
      events.push({ feed: window.feed, p, at: p.time + minute });
    });
    assert.deepEqual(proof.archiveGaps, []);
    assert.equal(events.length, (window.to - window.from) / minute);
  }
  for (const p of run.references) {
    const funding = p.origin === 'okx:realizedRate',
      feed = funding ? 'funding' : 'delivery';
    assert.equal(i.venue, 'okx');
    if (funding) assert.equal(i.segment, 'SWAP');
    else assert.equal(i.expires, p.time);
    const stored = await reference(request, h.key, feed, p.time, p.time + 1);
    assert.deepEqual(
      { ...stored, received: 0 },
      { ...p, received: 0 },
      'Different settlement reference',
    );
    events.push({ feed, p, at: p.time });
  }
  // Stable sort preserves mark before assessment at a shared boundary.
  return events.sort((a, b) => a.at - b.at);
}

export async function observations(request, run, points) {
  const h = run.header,
    params = run.request.parameters;
  const window = { key: h.key, feed: h.feed, from: h.first, to: h.last + 1 };
  const inputs = await references(request, run);
  const origins = new Set();
  const { record, finish } = inputDigest();
  let cursor = 0,
    mark,
    matched = 0,
    maxLag = 0,
    pricedAt = 0,
    available;
  function release(at) {
    while (cursor < inputs.length && inputs[cursor].at <= at) {
      const x = inputs[cursor++];
      assert.ok(
        Number.isSafeInteger(x.p.received) && x.p.received >= x.at && x.p.received <= h.finished,
        'Cannot confirm reference receipt',
      );
      pricedAt = Math.max(pricedAt, x.p.received);
      if (x.feed === 'mark1m') mark = x;
      record(x.feed, x.p);
    }
  }
  const proof = await scan(request, window, (p) => {
    const sample = points.get(p.sequence);
    if (!sample) return; // A later repair or another reader's boundary record.
    matched++;
    assert.equal(sample.time, p.time, 'Market event time differs');
    assert.equal(sample.price, p.price, 'Market price differs');
    assert.equal(sample.volume, p.quantity, 'Market volume differs');
    assert.ok(units(p.price) > 0n && units(p.quantity) > 0n);
    assert.ok(['buy', 'sell'].includes(p.side));
    assert.ok(
      h.feed === 'trades' ? /^okx:trades-all:/.test(p.origin) : p.origin === 'binance:aggTrade',
      'No WebSocket witness for ' + p.sequence + '; the archive may contain an earlier REST copy',
    );
    assert.ok(
      Number.isSafeInteger(p.received) &&
        p.received >= Math.max(h.started, p.time) &&
        p.received <= h.finished,
      'Cannot verify local receipt time for ' + p.sequence,
    );
    maxLag = Math.max(maxLag, p.received - p.time);
    release(p.time);
    if (sample.reset) available = Math.max(pricedAt, p.received, p.time + params.dataLatencyMs);
    sample.available = available;
    sample.side = p.side;
    origins.add(p.origin);
    if (run.instrument.model === 'future') {
      assert.equal(mark?.at, closeAt(p.time));
      assert.equal(mark.p.price, sample.mark);
    }
    record(h.feed, p);
  });
  assert.equal(matched, points.size, 'Missing public observations');
  release(Infinity);
  const inputHash = finish();
  assert.equal(
    inputHash,
    run.inputHash,
    run.instrument.model === 'future' && run.gaps[0]?.from < h.first
      ? 'Cannot prove the input digest: an unobserved mark prefix may have loaded before the first fresh trade'
      : 'Archived events or references do not reproduce the input digest',
  );
  return {
    ...proof,
    matched,
    sources: [...origins].sort(),
    maxReceiptLagMs: maxLag,
    referenceInputs: inputs.length,
    inputHash,
  };
}
