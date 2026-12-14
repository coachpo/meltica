// /markets/events includes raw observations even inside unverified spans.
// A replay must mark each such span rather than release those points.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';

export function inputDigest() {
  const digest = createHash('sha256');
  // Same field order as market.Point. Receipt time is a local observation,
  // not part of the economic input fingerprint.
  const record = (feed, p) =>
    digest.update(
      feed +
        '\0' +
        JSON.stringify({ ...p, received: 0 }, [
          'time',
          'sequence',
          'received',
          'origin',
          'price',
          'quantity',
          'side',
          'open',
          'high',
          'low',
          'firstId',
          'lastId',
        ]) +
        '\n',
    );
  return { record, finish: () => 'sha256:' + digest.digest('hex') };
}

export function sequence(raw) {
  assert.equal(typeof raw, 'string', 'Trade sequence must be lossless');
  assert.match(raw, /^(?:0|[1-9]\d*)$/);
  return BigInt(raw);
}

export async function scan(request, window, visit) {
  const query = new URLSearchParams({ ...window, limit: 50000 });
  let gaps,
    prior,
    seen = 0,
    pages = 0;
  do {
    const page = await request('/markets/events?' + query);
    pages++;
    for (const [key, val] of Object.entries(window))
      assert.equal(page[key], val, 'Archive window mismatch: ' + key);
    assert.ok(Array.isArray(page.gaps), 'Coverage is unknown');
    if (gaps) assert.deepEqual(page.gaps, gaps, 'Archive coverage changed during verification');
    gaps = page.gaps;
    for (const p of page.items) {
      assert.ok(Number.isSafeInteger(p.time) && window.from <= p.time && p.time < window.to);
      const n = sequence(p.sequence);
      if (prior)
        assert.ok(
          prior.time <= p.time && sequence(prior.sequence) < n,
          'Archive cursor or sequence regressed',
        );
      prior = p;
      seen++;
      visit(p);
    }
    if (page.next === undefined) break;
    assert.ok(page.items.length > 0);
    assert.deepEqual(page.next, { time: prior.time, sequence: prior.sequence });
    query.set('cursorTime', String(page.next.time));
    query.set('cursorId', page.next.sequence);
  } while (true);
  return { pages, archived: seen, archiveGaps: gaps };
}

// Measure receipt separately from verification. Read-only success means
// the two representations agree, not that the interval has full coverage.
export async function checkReplay(request, window, observe) {
  const started = performance.now();
  const raw = await request('/markets/replay?' + new URLSearchParams({ ...window, speed: 0 }));
  const elapsed = performance.now() - started;
  const lines = raw.trimEnd().split('\n');
  const header = JSON.parse(lines[0]);
  const { venue, segment, nativeId } = header.instrument;
  assert.ok(
    [venue, segment, nativeId].every((value) => typeof value === 'string' && value.length > 0),
    'Incomplete replay instrument',
  );
  assert.equal(header.instrument.key, window.key, 'Wrong replay instrument');
  assert.equal([venue, segment, nativeId].join(':'), window.key, 'Replay identity mismatch');
  assert.deepEqual(header.window, window, 'Wrong replay interval');
  assert.ok(Array.isArray(header.gaps), 'Replay coverage is unknown');
  assert.deepEqual(JSON.parse(lines.at(-1)), { complete: true }, 'Missing replay trailer');

  let row = 1,
    gap = 0,
    replayed = 0,
    skipUntil = window.from;
  const bar = window.feed === '1m' || window.feed === 'mark1m';
  function checkGapsThrough(time) {
    while (gap < header.gaps.length && header.gaps[gap].from <= time) {
      const span = header.gaps[gap++];
      assert.ok(Number.isSafeInteger(span.from) && Number.isSafeInteger(span.to));
      assert.ok(
        skipUntil <= span.from && span.from < span.to && span.to <= window.to,
        'Invalid gap',
      );
      assert.deepEqual(JSON.parse(lines[row++]), { gap: span }, 'Missing or misplaced gap');
      skipUntil = span.to;
    }
  }

  const proof = await scan(request, window, (point) => {
    checkGapsThrough(point.time);
    if (point.time < skipUntil) return;
    const availableAt = point.time + (bar ? 60000 : 0);
    assert.deepEqual(
      JSON.parse(lines[row++]),
      { point, availableAt },
      'Replay point mismatch at ' + point.sequence,
    );
    observe?.(point, replayed);
    replayed++;
  });
  assert.deepEqual(proof.archiveGaps, header.gaps, 'Archive coverage changed during verification');
  checkGapsThrough(window.to);
  assert.equal(gap, header.gaps.length, 'Invalid trailing gap');
  assert.equal(row, lines.length - 1, 'Unexpected replay records');
  return {
    window,
    ...proof,
    replayed,
    excluded: proof.archived - replayed,
    bytes: Buffer.byteLength(raw),
    httpMs: Number(elapsed.toFixed(2)),
    replayedPerSecond: Math.round((replayed * 1000) / elapsed),
  };
}
