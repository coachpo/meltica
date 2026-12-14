import test from 'node:test';
import assert from 'node:assert/strict';
import { checkReplay } from './archive-evidence.mjs';

const key = 'okx:SPOT:X-Y';
const instrument = { key, venue: 'okx', segment: 'SPOT', nativeId: 'X-Y' };
const range = { key, feed: 'trades', from: 100, to: 150 };
function sample() {
  const items = [100, 100, 109, 110, 125, 140].map((time, index) => ({
    time,
    sequence: String(9007199254740991n + BigInt(index)),
    price: '12.5',
    received: time + 1,
    quantity: '0.005',
    origin: 'fixture',
  }));
  const gaps = [
    { from: 109, to: 125 },
    { from: 141, to: 150 },
  ];
  const event = (point) => ({ point, availableAt: point.time });
  const lines = [
    { window: range, instrument: { ...instrument }, gaps },
    event(items[0]),
    event(items[1]),
    { gap: gaps[0] },
    event(items[4]),
    event(items[5]),
    { gap: gaps[1] },
    { complete: true },
  ];
  let page = 0;
  const request = async (path, body) => {
    assert.equal(body, undefined);
    const url = new URL(path, 'http://localhost');
    for (const [field, value] of Object.entries(range))
      assert.equal(url.searchParams.get(field), String(value));
    if (url.pathname === '/markets/replay') {
      assert.equal(url.searchParams.get('speed'), '0');
      return lines.map((row) => JSON.stringify(row)).join('\n') + '\n';
    }
    assert.equal(url.pathname, '/markets/events');
    if (!page++) {
      assert.equal(url.searchParams.has('cursorTime'), false);
      return {
        ...range,
        items: items.slice(0, 1),
        gaps,
        next: { time: 100, sequence: items[0].sequence },
      };
    }
    assert.equal(url.searchParams.get('cursorTime'), '100');
    assert.equal(url.searchParams.get('cursorId'), items[0].sequence);
    return { ...range, items: items.slice(1), gaps };
  };
  return { request, lines, items };
}

test('replay checks paginated ties and omits only the half-open gaps', async () => {
  const visited = [];
  const { request, items } = sample();
  const proof = await checkReplay(request, range, (p) => visited.push(p));
  assert.equal(proof.pages, 2);
  assert.equal(proof.archived, 6);
  assert.equal(proof.replayed, 4);
  assert.equal(proof.excluded, 2);
  assert.equal(proof.archiveGaps.length, 2);
  assert.deepEqual(visited, [items[0], items[1], items[4], items[5]]);
});

test('rejects wrong windows, unproven points, lost gaps and interrupted output', async () => {
  for (const change of [
    ({ lines }) => {
      lines[0].window = { ...range, to: range.to + 1 };
    },
    ({ lines }) => {
      lines[0].instrument.key = 'okx:MARGIN:X-Y';
    },
    ({ lines }) => {
      lines[0].instrument.segment = 'MARGIN';
    },
    ({ lines }) => {
      delete lines[0].instrument.nativeId;
    },
    ({ lines }) => {
      lines[2].availableAt++;
    },
    ({ lines }) => {
      lines[4].point = { ...lines[4].point, price: '0' };
    },
    ({ lines, items }) => {
      lines.splice(4, 0, { point: items[2], availableAt: items[2].time });
    },
    ({ lines }) => {
      lines.splice(6, 1);
    },
    ({ lines }) => {
      lines.pop();
    },
    ({ lines }) => {
      lines.push({ complete: true });
    },
    ({ items }) => {
      items[1].sequence = items[0].sequence;
    },
  ]) {
    const input = sample();
    change(input);
    await assert.rejects(checkReplay(input.request, range));
  }
});

test('a closing price and a mark are both available only at the end of the minute', async () => {
  for (const feed of ['1m', 'mark1m']) {
    const window = { key, feed, from: 60000, to: 120000 };
    const point = {
      time: 60000,
      sequence: '60000',
      price: '3.01',
      origin: 'fixture',
      received: 120001,
    };
    const row = { point, availableAt: 120000 };
    const request = async (path) =>
      path.startsWith('/markets/events?')
        ? { ...window, items: [point], gaps: [] }
        : [{ window, instrument, gaps: [] }, row, { complete: true }]
            .map((r) => JSON.stringify(r))
            .join('\n');
    assert.equal((await checkReplay(request, window)).replayed, 1);
    row.availableAt = point.time;
    await assert.rejects(checkReplay(request, window), /Replay point mismatch/);
  }
});
