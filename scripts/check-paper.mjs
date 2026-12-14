// Compare a completed paper run with the actual public rows in the local
// archive. This is a witness check, not a reconstruction of an exchange queue.
import assert from 'node:assert/strict';
import { checkSpot } from './check-spot.mjs';
import { sequence } from './archive-evidence.mjs';
import { observations } from './paper-evidence.mjs';
import { verifyFills } from './execution-evidence.mjs';

// A span reports unverified continuity, not an absence of prints.
// Adjacent quiet intervals are coalesced by the gateway. Require evidence
// for each interior restart and start a fresh order epoch at every one.
function indexPoints(run) {
  const {
    gaps,
    header: h,
    request: { parameters: p },
  } = run;
  const points = new Map();
  let previous,
    barrier = 0,
    after = 0,
    ageBreaks = 0,
    sequenceBreaks = 0;
  for (const [n, g] of gaps.entries()) {
    assert.ok(
      Number.isSafeInteger(g.from) &&
        Number.isSafeInteger(g.to) &&
        g.from < g.to &&
        (!n || gaps[n - 1].to <= g.from),
      'Invalid interruption order',
    );
  }
  for (const observation of run.result.curve) {
    if (observation.kind !== 'market') continue;
    const { time } = observation,
      seq = sequence(observation.sequence);
    let reset = !previous;
    if (previous) {
      const prior = sequence(previous.sequence);
      assert.ok(previous.time <= time && prior < seq, 'Paper events out of order');
      const skipped = seq > prior + 1n,
        stale = time - previous.time > p.maxAgeMs;
      if (skipped) sequenceBreaks++;
      if (stale) ageBreaks++;
      if (skipped || stale) {
        const gap = gaps[barrier];
        assert.ok(
          gap && gap.from <= previous.time && gap.to >= time,
          'Missing stream interruption',
        );
        reset = true;
      }
    }
    while (barrier < gaps.length && gaps[barrier].to <= time) {
      reset = true;
      barrier++;
    }
    if (reset) after = time;
    const open = gaps[barrier];
    assert.ok(
      !open || time <= open.from || (previous && time === after),
      'Unexplained observation within interruption',
    );
    points.set(observation.sequence, { ...observation, reset, consumed: 0n });
    previous = observation;
  }
  assert.equal(points.size, h.observations);
  assert.equal(points.values().next().value.time, h.first);
  assert.equal(previous.time, h.last);
  return { points, ageBreaks, sequenceBreaks, unverifiedIntervals: gaps.length };
}

export async function checkPaper(request, id) {
  assert.match(id, /^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/i);
  const run = await request('/simulations/' + id);
  const {
    header: h,
    result: r,
    instrument: i,
    request: { parameters: p, window },
  } = run;
  assert.equal(h.id, id);
  assert.equal(h.mode, 'paper');
  assert.ok(
    Number.isSafeInteger(h.started) &&
      Number.isSafeInteger(h.finished) &&
      h.started <= h.finished &&
      ['stopped', 'complete', 'partial', 'halted'].includes(h.state),
    'Select a finished paper session',
  );
  if (h.state === 'halted') assert.equal(r.halted, 'maintenance_breach');
  assert.equal(h.key, i.key);
  assert.equal(h.key, [i.venue, i.segment, i.nativeId].join(':'));
  assert.ok(i.venue === 'okx' || (i.venue === 'binance' && i.segment === 'SPOT'));
  const models = { SPOT: 'spot', SWAP: 'future', FUTURES: 'future', OPTION: 'longOption' };
  assert.ok(
    Object.hasOwn(models, i.segment) && i.model === models[i.segment],
    'Unsupported execution model',
  );
  assert.equal(h.feed, i.venue === 'okx' ? 'trades' : 'aggTrades');
  assert.deepEqual(window, { key: h.key, feed: h.feed, from: 0, to: 0 });
  assert.match(h.hash, /^sha256:[0-9a-f]{64}$/);
  assert.match(run.inputHash, /^sha256:[0-9a-f]{64}$/);
  assert.ok(h.observations > 0 && h.fills > 0, 'Need actual public prints and simulated fills');
  assert.equal(h.fills, r.fills.length);
  assert.equal(h.orders, r.orders.length);
  assert.ok(
    Number.isSafeInteger(p.orderLatencyMs) &&
      p.orderLatencyMs >= 0 &&
      Number.isSafeInteger(p.maxAgeMs) &&
      p.maxAgeMs > 0,
  );
  assert.ok(Number.isSafeInteger(p.dataLatencyMs) && p.dataLatencyMs >= 0);
  const { points, ...continuity } = indexPoints(run);
  const proof = await observations(request, run, points);
  assert.ok(proof.maxReceiptLagMs <= p.maxAgeMs, 'Archive receipt exceeds the scenario age');
  verifyFills(run, points);
  return {
    id,
    key: h.key,
    feed: h.feed,
    state: h.state,
    model: run.modelVersion,
    strategy: h.hash,
    contract: run.request.contract ?? 1,
    ...proof,
    maxAgeMs: p.maxAgeMs,
    ...continuity,
    orders: h.orders,
    fills: h.fills,
    firstFill: r.fills[0].id,
    lastFill: r.fills.at(-1).id,
    ...(i.segment === 'SPOT' ? { spot: checkSpot(run) } : {}),
  };
}
