import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import test from 'node:test';
import { checkPrints } from './check-prints.mjs';

const id = '1ca59ef0-6c8c-4368-9d79-d75313a36919';
const pin = 'sha256:' + '7'.repeat(64);

function sample(venue = 'binance') {
  const aggregate = venue === 'binance';
  const nativeId = aggregate ? 'XY' : 'X-Y';
  const key = venue + ':SPOT:' + nativeId;
  const feed = aggregate ? 'aggTrades' : 'trades';
  const window = { key, feed, from: 1000, to: 1100 };
  const instrument = {
    key,
    venue,
    segment: 'SPOT',
    nativeId,
    model: 'spot',
    base: 'X',
    quote: 'Y',
    tick: '1',
    step: '0.1',
  };
  const print = (n, time, price, quantity) => ({
    time,
    sequence: String(9007199254740991n + BigInt(n)),
    received: 3000,
    origin: aggregate ? 'binance:aggTrades' : 'okx:history-trades:0',
    price,
    quantity,
    side: 'sell',
    ...(aggregate ? { firstId: String(2 * n), lastId: String(2 * n + 1) } : {}),
  });
  const prints = [
    print(1, 1010, '101', '1'),
    print(2, 1020, '100', '0.2'),
    print(3, 1020, '99', '0.3'),
    print(4, 1050, '102', '1'),
  ];
  const digest = () => {
    const hash = createHash('sha256');
    for (const p of prints) hash.update(feed + '\0' + JSON.stringify({ ...p, received: 0 }) + '\n');
    return 'sha256:' + hash.digest('hex');
  };
  // Rest 0.5 X at 100. Two prints on different pages share the same
  // millisecond. Both fill at the limit even though the second marks at 99.
  function balance(cash, free, frozen, position, equity, pnl) {
    return {
      cash,
      free,
      frozen,
      position,
      equity,
      pnl,
      unrealized: pnl,
      heldUnits: '0',
      margin: '0',
      maintenance: '0',
      realized: '0',
      fees: '0',
      funding: '0',
    };
  }
  const wallet = [
    balance('1000', '1000', '0', '0', '1000', '0'),
    balance('980', '950', '30', '0.2', '1000', '0'),
    balance('950', '950', '0', '0.5', '999.5', '-0.5'),
    balance('950', '950', '0', '0.5', '1001', '1'),
  ];
  const fills = prints.slice(1, 3).map((p, index) => ({
    id: 'F' + index,
    orderId: 'A',
    time: p.time,
    sequence: p.sequence,
    price: '100',
    quantity: p.quantity,
    side: 'BUY',
    liquidity: 'maker',
    fee: '0',
    feeAsset: 'X',
  }));
  const curve = prints.map(({ time, sequence, price, quantity }, i) => ({
    kind: 'market',
    time,
    sequence,
    price,
    volume: quantity,
    mark: price,
    position: wallet[i].position,
    equity: wallet[i].equity,
    pnl: wallet[i].pnl,
    drawdownPct: i === 2 ? '0.05' : '0',
    realized: '0',
    fees: '0',
    funding: '0',
  }));
  const result = {
    currency: 'Y',
    initialEquity: '1000',
    balance: wallet[3],
    maxDrawdownPct: '0.05',
    orders: [
      {
        id: 'A',
        side: 'BUY',
        type: 'LIMIT',
        price: '100',
        tif: 'GTC',
        quantity: '0.5',
        sent: 1011,
        due: 1012,
        accepted: 1012,
        completed: 1020,
        filled: '0.5',
        average: '100',
        state: 'FILLED',
      },
    ],
    fills,
    curve,
    account: [
      {
        kind: 'ACK',
        orderId: 'A',
        time: 1012,
        balance: balance('1000', '950', '50', '0', '1000', '0'),
      },
      { kind: 'PARTIAL', orderId: 'A', fillId: 'F0', time: 1020, balance: wallet[1] },
      { kind: 'FILLED', orderId: 'A', fillId: 'F1', time: 1020, balance: wallet[2] },
    ],
  };
  const run = {
    modelVersion: 'event-book/7',
    instrument,
    result,
    gaps: [],
    references: [],
    inputHash: digest(),
    header: {
      id,
      key,
      feed,
      mode: 'backtest',
      state: 'complete',
      started: 8000,
      finished: 8010,
      first: 1010,
      last: 1050,
      observations: 4,
      orders: 1,
      fills: 2,
      currency: 'Y',
      equity: '1001',
      pnl: '1',
      maxDrawdownPct: '0.05',
      strategy: 'rest',
      hash: pin,
    },
    request: {
      window: { ...window },
      contract: 1,
      selector: 'rest@' + pin,
      parameters: {
        base: '0',
        cash: '1000',
        makerBps: '0',
        takerBps: '0',
        halfSpreadBps: '0',
        slippageBps: '0',
        participationPct: '100',
        dataLatencyMs: 1,
        orderLatencyMs: 1,
      },
    },
  };
  const gaps = [];
  const request = async (path, body) => {
    assert.equal(body, undefined);
    if (path === '/simulations/' + id) return run;
    const url = new URL(path, 'http://127.0.0.1');
    for (const [k, v] of Object.entries(window)) assert.equal(url.searchParams.get(k), String(v));
    if (url.pathname === '/markets/replay') {
      return [
        { instrument, window, gaps },
        ...prints.map((point) => ({ point, availableAt: point.time })),
        ...gaps.map((gap) => ({ gap })),
        { complete: true },
      ]
        .map((row) => JSON.stringify(row) + '\n')
        .join('');
    }
    assert.equal(url.pathname, '/markets/events');
    const next = { time: prints[1].time, sequence: prints[1].sequence };
    if (!url.searchParams.has('cursorId'))
      return { ...window, items: prints.slice(0, 2), gaps, next };
    assert.equal(url.searchParams.get('cursorId'), next.sequence);
    assert.equal(url.searchParams.get('cursorTime'), String(next.time));
    return { ...window, items: prints.slice(2), gaps };
  };
  return { request, run, prints, fills, digest, curve, gaps };
}

test('replays spot executions across tied prints without a candle delay', async () => {
  for (const venue of ['okx', 'binance']) {
    const { request } = sample(venue);
    const proof = await checkPrints(request, id);
    assert.equal(proof.pages, 2);
    assert.equal(proof.prints, 4);
    assert.equal(proof.fills, 2);
    assert.equal(proof.firstSequence, '9007199254740992');
    assert.equal(proof.lastSequence, '9007199254740995');
    assert.equal(proof.spot.netPnl, '1');
    assert.deepEqual(proof.spot.holds, { checked: 3, unverified: 0 });
  }
});

test('a zero-delay order at the first print cannot invent a crossing quote', async () => {
  const { request, run, prints, fills, digest } = sample();
  Object.assign(run.request.parameters, { orderLatencyMs: 0, dataLatencyMs: 0 });
  Object.assign(run.result.orders[0], { sent: 1010, due: 1010, accepted: 1010 });
  run.result.account[0].time = 1010;
  await checkPrints(request, id);
  // Only 101 was visible at acceptance. The buy at 100 had to rest.
  fills[0].liquidity = 'taker';
  await assert.rejects(checkPrints(request, id), /Liquidity inconsistent/);
  prints[1].side = 'buy';
  run.inputHash = digest();
  await assert.rejects(checkPrints(request, id), /Liquidity inconsistent/);
  fills[0].liquidity = 'maker';
  await assert.rejects(checkPrints(request, id), /Wrong aggressor/);
});

test('two tied partial executions cannot infer two different order arrivals', async () => {
  const { request, run, prints, fills, digest, curve } = sample();
  const { account, orders } = run.result;
  run.request.parameters.orderLatencyMs = 0;
  orders[0].sent = orders[0].due = orders[0].accepted = account[0].time = 1020;
  prints[2].price = curve[2].price = curve[2].mark = '100';
  Object.assign(curve[2], { equity: '1000', pnl: '0', drawdownPct: '0' });
  Object.assign(account[2].balance, { equity: '1000', pnl: '0', unrealized: '0' });
  run.header.maxDrawdownPct = run.result.maxDrawdownPct = '0';
  run.inputHash = digest();
  await checkPrints(request, id);
  // A second taker classification would require submitting between
  // these prints. That is impossible after the first already filled.
  fills[1].liquidity = 'taker';
  await assert.rejects(checkPrints(request, id), /Liquidity inconsistent/);
});

test('rejects an unconfirmed span even when every archived print lies outside it', async () => {
  const { request, gaps } = sample();
  gaps.push({ from: 1051, to: 1100 });
  await assert.rejects(checkPrints(request, id), /Incomplete spot history/);
});

test('requires a contiguous trade ID chain in addition to a consistent time window', async () => {
  const { request, prints, run, curve, digest } = sample('okx');
  prints[3].sequence = curve[3].sequence = '9007199254740996';
  run.inputHash = digest();
  await assert.rejects(checkPrints(request, id), /Missing trade sequence/);
});

test('checks side, original ID range, venue, time and sequence independently of curve prices', async () => {
  for (const change of [
    ({ prints }) => {
      prints[2].firstId = '5';
    },
    ({ prints, run, digest }) => {
      prints[2].firstId = '8';
      run.inputHash = digest();
    },
    ({ prints, run, digest }) => {
      prints[2].origin = 'okx:history-trades:0';
      run.inputHash = digest();
    },
    ({ prints, run, digest }) => {
      prints[2].side = 'buy';
      run.inputHash = digest();
    },
    ({ run }) => {
      run.header.first = 1000;
    },
    ({ run }) => {
      run.header.last = 1100;
    },
    ({ run }) => {
      run.request.window.feed = 'trades';
    },
    ({ curve }) => {
      curve[2].time += 60000;
    },
    ({ fills }) => {
      fills[1].sequence = fills[0].sequence;
    },
    ({ curve }) => {
      curve[2].volume = '0.5';
    },
  ]) {
    const fixture = sample();
    change(fixture);
    await assert.rejects(checkPrints(fixture.request, id), assert.AssertionError, String(change));
  }
});
