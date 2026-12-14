import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import test from 'node:test';
import { checkBars } from './check-bars.mjs';

const id = 'a4a9d827-62e2-4531-94e1-4d286fe1277e';
const minute = 60_000;

function sample(venue = 'binance') {
  const nativeId = venue === 'binance' ? 'XY' : 'X-Y';
  const key = venue + ':SPOT:' + nativeId;
  const window = { key, feed: '1m', from: minute, to: 5 * minute };
  const bars = ['101', '100', '99', '102'].map((price, n) => ({
    time: (n + 1) * minute,
    sequence: String((n + 1) * minute),
    received: 10 * minute,
    origin: venue === 'binance' ? 'binance:klines' : 'okx:history-candles',
    price,
    quantity: '1',
    open: price,
    high: price,
    low: price,
  }));
  const digest = createHash('sha256');
  for (const p of bars) digest.update('1m\0' + JSON.stringify({ ...p, received: 0 }) + '\n');

  // Start with 1 X @ 101. Buy 0.5 @ 100: cost 151 over 1.5 X. Selling
  // 0.5 @ 99 releases 50 1/3 and realizes -5/6. Selling the remaining
  // unit @ 102 releases the residual 100 2/3 and leaves exactly 1000.5.
  const balance = (cash, position, equity, pnl, realized, unrealized) => ({
    cash,
    position,
    equity,
    pnl,
    realized,
    unrealized,
    free: cash,
    frozen: '0',
    heldUnits: '0',
    margin: '0',
    maintenance: '0',
    fees: '0',
    funding: '0',
  });
  const accounts = [
    balance('899', '1', '1000', '0', '0', '0'),
    balance('849', '1.5', '999', '-1', '0', '-1'),
    balance(
      '898.5',
      '1',
      '997.5',
      '-2.5',
      '-0.833333333333333333333333',
      '-1.666666666666666666666667',
    ),
    balance('1000.5', '0', '1000.5', '0.5', '0.5', '0'),
  ];
  const curve = bars.map(({ price, time, sequence }, k) => ({
    kind: 'market',
    time: time + minute,
    sequence,
    price,
    mark: price,
    volume: '1',
    position: accounts[k].position,
    equity: accounts[k].equity,
    pnl: accounts[k].pnl,
    realized: accounts[k].realized,
    drawdownPct: ['0', '0.1', '0.25', '0'][k],
    fees: '0',
    funding: '0',
  }));
  const orders = [],
    fills = [],
    account = [];
  for (const [k, quantity] of ['0.5', '0.5', '1'].entries()) {
    const buy = k === 0;
    const side = buy ? 'BUY' : 'SELL';
    const sent = curve[k].time + 100,
      due = sent + 100;
    const { time, sequence, price } = curve[k + 1];
    const orderId = 'order-' + k,
      fillId = 'fill-' + k;
    orders.push({
      id: orderId,
      side,
      quantity,
      sent,
      due,
      accepted: due,
      completed: time,
      ...(buy ? { type: 'LIMIT', tif: 'GTC', price: '102' } : { type: 'MARKET', tif: 'IOC' }),
      state: 'FILLED',
      filled: quantity,
      average: price,
    });
    fills.push({
      id: fillId,
      orderId,
      time,
      sequence,
      side,
      price,
      quantity,
      liquidity: 'taker',
      fee: '0',
      feeAsset: buy ? 'X' : 'Y',
    });
    const hold = buy ? { free: '848', frozen: '51' } : { heldUnits: quantity };
    account.push(
      { kind: 'ACK', orderId, time: due, balance: { ...accounts[k], ...hold } },
      { kind: 'FILLED', orderId, fillId, time, balance: { ...accounts[k + 1] } },
    );
  }
  const instrument = {
    key,
    nativeId,
    venue,
    segment: 'SPOT',
    model: 'spot',
    base: 'X',
    quote: 'Y',
    step: '0.1',
    tick: '0.1',
  };
  const run = {
    header: {
      id,
      mode: 'backtest',
      state: 'complete',
      key,
      feed: '1m',
      first: 2 * minute,
      last: 5 * minute,
      strategy: 'probe',
      started: 650000,
      finished: 651000,
      observations: 4,
      orders: 3,
      fills: 3,
      currency: 'Y',
      equity: '1000.5',
      pnl: '0.5',
      maxDrawdownPct: '0.25',
      hash: 'sha256:' + '3'.repeat(64),
    },
    request: {
      window: { ...window },
      contract: 2,
      selector: 'probe@sha256:' + '3'.repeat(64),
      parameters: {
        base: '1',
        cash: '899',
        makerBps: '0',
        takerBps: '0',
        halfSpreadBps: '0',
        slippageBps: '0',
        participationPct: '100',
        dataLatencyMs: 100,
        orderLatencyMs: 100,
      },
    },
    instrument: { ...instrument },
    modelVersion: 'event-book/7',
    references: [],
    gaps: [],
    inputHash: 'sha256:' + digest.digest('hex'),
    result: {
      currency: 'Y',
      initialEquity: '1000',
      balance: accounts.at(-1),
      maxDrawdownPct: '0.25',
      curve,
      orders,
      fills,
      account,
    },
  };
  const request = async (path) => {
    if (path === '/simulations/' + id) return run;
    const { pathname, searchParams } = new URL(path, 'http://127.0.0.1');
    assert.equal(searchParams.get('key'), key);
    assert.equal(searchParams.get('from'), String(window.from));
    assert.equal(searchParams.get('to'), String(window.to));
    if (pathname === '/markets/events') return { ...window, gaps: [], items: bars };
    assert.equal(pathname, '/markets/replay');
    return [
      { instrument, window, gaps: [] },
      ...bars.map((point) => ({ point, availableAt: point.time + minute })),
      { complete: true },
    ]
      .map((row) => JSON.stringify(row) + '\n')
      .join('');
  };
  return { request, run, bars, orders, account, curve, window };
}

test('replays closed spot minutes and releases proportional cost, including the final remainder', async () => {
  const { request } = sample();
  const proof = await checkBars(request, id);
  assert.equal(proof.bars, 4);
  assert.equal(proof.fills, 3);
  assert.equal(proof.spot.realized, '0.5');
  assert.equal(proof.spot.unrealized, '0');
  assert.equal(proof.spot.maxDrawdownPct, '0.25');
  assert.deepEqual(proof.spot.nonFillMarks, { checked: 3, unverified: 0 });
});

test('checks the full archive but excludes a close exactly at spot delisting', async () => {
  const { request, run, bars, window } = sample('okx');
  const end = 6 * minute;
  window.to = run.request.window.to = run.instrument.expires = end;
  const last = { ...bars.at(-1), time: end - minute, sequence: String(end - minute) };
  bars.push(last);
  const proof = await checkBars(request, id);
  assert.equal(proof.bars, 4);
  assert.equal(proof.archived, 5);
  assert.equal(proof.inputHash, run.inputHash);
  run.instrument.expires = end - 1;
  await assert.rejects(checkBars(request, id), /after expiry/);
  run.instrument.expires = end + 1;
  await assert.rejects(checkBars(request, id), assert.AssertionError);
  run.instrument.expires = end;
  bars.pop();
  await assert.rejects(checkBars(request, id), assert.AssertionError);
});

test('ties accepted sells to actual held units and the later release', async () => {
  const { request, account } = sample();
  assert.equal(account[2].balance.heldUnits, '0.5');
  account[2].balance.heldUnits = '0';
  await assert.rejects(checkBars(request, id), /Spot held units/);
});

test('checks the unique first mark on a zero-latency market buy', async () => {
  const { request, run, account, orders, curve } = sample();
  Object.assign(run.request.parameters, { orderLatencyMs: 0, dataLatencyMs: 0 });
  for (const [k, order] of orders.entries()) {
    order.sent = order.due = order.accepted = curve[k].time;
    account[2 * k].time = curve[k].time;
  }
  Object.assign(orders[0], { type: 'MARKET', tif: 'IOC' });
  delete orders[0].price;
  // There is no older quote for this order, only the first close at 101.
  Object.assign(account[0].balance, { frozen: '50.5', free: '848.5' });
  const result = await checkBars(request, id);
  assert.deepEqual(result.spot.holds, { checked: 6, unverified: 0 });
  Object.assign(account[0].balance, { frozen: '0', free: '899' });
  await assert.rejects(checkBars(request, id), /Spot frozen/);
});

test('rounds available funds once, independently of total and frozen amounts', async () => {
  const { request, account } = sample();
  account[0].balance.free = '848.000000000000000000000001';
  await assert.rejects(checkBars(request, id), /Spot available/);
});

test('rejects a cancellation refusal before the terminal receipt or without a request', async () => {
  const { request, account, orders } = sample();
  const early = {
    ...account[0],
    kind: 'CANCEL_REJECTED',
    time: account[0].time + 1,
    reason: 'already_closed',
  };
  account.splice(1, 0, early);
  await assert.rejects(checkBars(request, id), /cancellation rejection/);
  const completed = orders[0].completed;
  orders[0].cancelAt = completed + 10;
  early.time = completed + 10;
  await assert.rejects(checkBars(request, id), /cancellation rejection/);
  account.splice(1, 1);
  const late = { ...early, balance: { ...account[1].balance } };
  account.splice(2, 0, late);
  await checkBars(request, id);
  // A later queued cancellation can have a separate rejection. The same
  // instruction cannot be due twice, nor arrive out of transport order.
  const second = { ...late };
  account.splice(3, 0, second);
  await assert.rejects(checkBars(request, id), /cancellation rejection/);
  second.time += 5;
  await checkBars(request, id);
  account.splice(3, 1);
  late.reason = 'requested';
  await assert.rejects(checkBars(request, id), /cancellation rejection/);
  late.reason = 'already_closed';
  delete orders[0].cancelAt;
  await assert.rejects(checkBars(request, id), /cancellation rejection/);
});

test('checks non-fill repricing independently of internal balance identities', async () => {
  const { request, account } = sample();
  // This ACK arrived between the second and third closes. The forged
  // wallet keeps both equity = initial + P&L and P&L = realized + unrealized.
  Object.assign(account[2].balance, { equity: '1099', pnl: '99', unrealized: '99' });
  await assert.rejects(checkBars(request, id), /Spot (unrealized|equity)/);
});

test('marks same-millisecond ACK valuations as unverified, not exempt from wallet checks', async () => {
  const { request, run, account, orders } = sample();
  run.request.parameters.orderLatencyMs = minute - 100;
  for (const [k, order] of orders.entries()) {
    order.due = order.accepted = order.completed;
    account[2 * k].time = order.due;
  }
  const proof = await checkBars(request, id);
  assert.deepEqual(proof.spot.nonFillMarks, { checked: 0, unverified: 3 });
  account[0].balance.equity = '1001';
  await assert.rejects(checkBars(request, id), /components do not add up/);
});

test('rejects a wrong order average even when the fills and account still agree', async () => {
  const { request, orders } = sample();
  orders[0].average = '99';
  await assert.rejects(checkBars(request, id), /average/);
});

test('rejects results for a different pinned version or unsupported contract', async () => {
  const { request, run } = sample();
  const pin = run.request.selector;
  for (const selector of [run.header.hash, run.header.hash.slice(7), 'Probe:v1', 'PROBE']) {
    run.request.selector = selector;
    await checkBars(request, id);
  }
  run.request.selector = pin;
  run.header.hash = 'sha256:' + '4'.repeat(64);
  await assert.rejects(checkBars(request, id), /hash/);
  run.header.hash = 'sha256:' + '3'.repeat(64);
  run.header.strategy = 'other';
  await assert.rejects(checkBars(request, id), /strategy name/i);
  run.header.strategy = 'probe';
  run.request.contract = 0;
  await assert.rejects(checkBars(request, id), /contract/);
});

test('rejects wrong input, clock, market, latency, fills and ledger values', async () => {
  for (const change of [
    ({ bars }) => {
      bars[2].high = '100';
    }, // hidden change: all closes still agree
    ({ bars }) => {
      bars[1].quantity = '0';
    },
    ({ bars }) => {
      bars.shift();
    },
    ({ run }) => {
      run.instrument.segment = 'MARGIN';
    },
    ({ run }) => {
      run.header.mode = 'paper';
    },
    ({ run }) => {
      run.header.state = 'partial';
    },
    ({ run }) => {
      run.header.first = minute;
    },
    ({ run }) => {
      run.request.parameters.dataLatencyMs++;
    },
    ({ run }) => {
      run.request.parameters.orderLatencyMs++;
    },
    ({ run }) => {
      run.request.parameters.slippageBps = '1';
    },
    ({ run }) => {
      run.request.parameters.participationPct = '99';
    },
    ({ run }) => {
      run.request.parameters.takerBps = '1';
    },
    ({ run }) => {
      run.result.fills[0].sequence = run.result.curve[0].sequence;
    },
    ({ orders }) => {
      orders[2].quantity = '2';
    },
    ({ curve }) => {
      curve[1].time -= minute;
    },
    ({ curve }) => {
      curve[2].realized = '-0.8';
    },
    ({ account }) => {
      account[2].balance.cash = '900';
    },
    ({ account }) => {
      account[3].balance.unrealized = '-1.6';
    },
  ]) {
    const f = sample();
    change(f);
    await assert.rejects(checkBars(f.request, id), assert.AssertionError, String(change));
  }
});
