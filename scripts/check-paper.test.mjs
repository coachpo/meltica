import assert from 'node:assert/strict';
import test from 'node:test';
import { createHash } from 'node:crypto';
import { checkPaper } from './check-paper.mjs';

const id = 'bb6fbd04-4295-450e-a920-f69129260573';
const key = 'okx:SPOT:X-Y';
const feed = 'trades';
function hash(rows) {
  const digest = createHash('sha256');
  for (const [feed, p] of rows)
    digest.update(feed + '\0' + JSON.stringify({ ...p, received: 0 }) + '\n');
  return 'sha256:' + digest.digest('hex');
}
function sample() {
  const raw = (n, time, price, quantity) => ({
    time,
    sequence: String(9007199254740991n + BigInt(n)),
    received: time + 5,
    origin: 'okx:trades-all:0',
    price,
    quantity,
    side: 'sell',
  });
  const data = [
    raw(0, 1000, '101', '1'),
    raw(1, 1000, '101', '1'),
    raw(2, 1050, '100', '1.5'),
    raw(3, 1100, '99', '1'),
  ];
  const order = (id, quantity, price, completed) => ({
    id,
    quantity,
    price,
    side: 'BUY',
    state: 'FILLED',
    type: 'LIMIT',
    tif: 'GTC',
    sent: 1005,
    due: 1010,
    accepted: 1010,
    filled: quantity,
    completed,
  });
  const orders = [order('A', '0.1', '102', 1050), order('B', '0.4', '100', 1100)];
  orders[0].average = '100.1';
  orders[1].average = '100';
  const fill = (id, orderId, point, quantity, price, liquidity) => ({
    id,
    orderId,
    time: point.time,
    sequence: point.sequence,
    quantity,
    price,
    liquidity,
    side: 'BUY',
    fee: '0.00002',
    feeAsset: 'X',
  });
  const fills = [
    fill('A1', 'A', data[2], '0.1', '100.1', 'taker'),
    fill('B1', 'B', data[2], '0.2', '100', 'maker'),
    fill('B2', 'B', data[3], '0.2', '100', 'maker'),
  ];
  // A takes 0.1 @ 100.1, then B rests at 100 over two prints.
  // Fees debited in X total 0.00006 X or 0.006002 Y at execution.
  const balance = (cash, position, equity, pnl, fees) => ({
    cash,
    position,
    equity,
    pnl,
    fees,
    funding: '0',
    heldUnits: '0',
    free: cash,
    frozen: '0',
    realized: fees === '0' ? '0' : '-' + fees,
    unrealized: '0',
    margin: '0',
    maintenance: '0',
  });
  const wallets = [
    balance('989.99', '0.09998', '999.988', '-0.012', '0.002002'),
    balance('969.99', '0.29996', '999.986', '-0.014', '0.004002'),
    balance('949.99', '0.49994', '999.48406', '-0.51594', '0.006002'),
  ];
  Object.assign(wallets[0], { free: '949.99', frozen: '40', unrealized: '-0.009998' });
  Object.assign(wallets[1], { free: '949.99', frozen: '20', unrealized: '-0.009998' });
  Object.assign(wallets[2], { unrealized: '-0.509938' });
  const account = fills.map((f, n) => ({
    balance: wallets[n],
    fillId: f.id,
    orderId: f.orderId,
    time: f.time,
    kind: n === 1 ? 'PARTIAL' : 'FILLED',
  }));
  const curve = data.slice(1).map((p, n) => ({
    ...(n === 0 ? balance('1000', '0', '1000', '0', '0') : wallets[n]),
    drawdownPct: ['0', '0.0014', '0.051594'][n],
    mark: p.price,
    time: p.time,
    sequence: p.sequence,
    kind: 'market',
    price: p.price,
    volume: p.quantity,
  }));
  const run = {
    header: {
      id,
      mode: 'paper',
      state: 'stopped',
      key,
      feed,
      started: 950,
      first: 1000,
      last: 1100,
      finished: 1200,
      observations: 3,
      fills: 3,
      orders: 2,
      currency: 'Y',
      maxDrawdownPct: '0.051594',
      pnl: '-0.51594',
      equity: '999.48406',
      hash: 'sha256:' + '1'.repeat(64),
    },
    references: [],
    inputHash: hash(data.slice(1).map((p) => [feed, p])),
    modelVersion: 'event-book/7',
    instrument: {
      key,
      model: 'spot',
      base: 'X',
      quote: 'Y',
      nativeId: 'X-Y',
      venue: 'okx',
      segment: 'SPOT',
      tick: '0.1',
      step: '0.1',
    },
    request: {
      window: { key, feed, from: 0, to: 0 },
      contract: 2,
      parameters: {
        cash: '1000',
        base: '0',
        makerBps: '1',
        takerBps: '2',
        dataLatencyMs: 5,
        halfSpreadBps: '1',
        slippageBps: '2',
        orderLatencyMs: 5,
        maxAgeMs: 100,
        participationPct: '20',
      },
    },
    result: {
      currency: 'Y',
      initialEquity: '1000',
      maxDrawdownPct: '0.051594',
      balance: { ...wallets[2], frozen: '0', heldUnits: '0', free: '949.99' },
      curve,
      orders,
      fills,
      account: [
        ...orders.map((o, n) => ({
          kind: 'ACK',
          orderId: o.id,
          time: o.due,
          balance: {
            ...balance('1000', '0', '1000', '0', '0'),
            free: n ? '949.8' : '989.8',
            frozen: n ? '50.2' : '10.2',
          },
        })),
        ...account,
      ],
    },
    gaps: [],
  };
  const page = {
    key,
    feed,
    from: 1000,
    to: 1101,
    gaps: [
      { from: 1000, to: 1001 },
      { from: 1100, to: 1101 },
    ],
  };
  const next = { time: data[1].time, sequence: data[1].sequence };
  const request = async (path) => {
    if (path === '/simulations/' + id) return run;
    const url = new URL(path, 'http://127.0.0.1');
    assert.equal(url.pathname, '/markets/events');
    const q = url.searchParams;
    if (!q.has('cursorId')) return { ...page, next, items: data.slice(0, 2) };
    assert.equal(q.get('cursorId'), data[1].sequence);
    assert.equal(q.get('cursorTime'), '1000');
    return { ...page, items: data.slice(2) };
  };
  return { request, run, orders, fills, account, curve, data, page, next };
}

test('reconciles partial fills with a shared event budget and a lossless page cursor', async () => {
  const { request } = sample();
  const result = await checkPaper(request, id);
  assert.equal(result.pages, 2);
  assert.equal(result.archived, 4);
  assert.equal(result.matched, 3);
  assert.equal(result.archiveGaps.length, 2);
  assert.equal(result.unverifiedIntervals, 0);
  assert.equal(result.maxReceiptLagMs, 5);
  assert.equal(result.fills, 3);
  assert.equal(result.spot.netPnl, '-0.51594');
  assert.equal(result.spot.realized, '-0.006002');
  assert.equal(result.spot.unrealized, '-0.509938');
  assert.equal(result.spot.costBasis, 'recomputed');
});

test('rejects premature hold releases even with unchanged cash, positions and equity', async () => {
  for (const [k, released] of [
    [0, '10.2'],
    [1, '10.2'],
    [2, '0.01'],
    [3, '20'],
  ]) {
    const { request, run } = sample();
    const before = run.result.account[k].balance;
    const free = ['1000', '960', '950', '969.99'][k];
    const frozen = ['0', '40', '39.99', '0'][k];
    Object.assign(before, { free, frozen });
    await assert.rejects(checkPaper(request, id), /Spot frozen/, 'early release of ' + released);
  }
  const { request, account } = sample();
  account[0].balance.heldUnits = '0.01';
  await assert.rejects(checkPaper(request, id), /Spot held units/);
});

test('a market buy holds the rounded offer with OKX headroom, not the eventual fill price', async () => {
  const { request, run, orders } = sample();
  Object.assign(orders[0], { type: 'MARKET', tif: 'IOC' });
  delete orders[0].price;
  const [a, b] = run.result.account;
  // ceil(101 × 1.0003, 0.1) × 0.1 × 1.05. B additionally locks 0.4 × 100.
  Object.assign(a.balance, { frozen: '10.6155', free: '989.3845' });
  Object.assign(b.balance, { frozen: '50.6155', free: '949.3845' });
  const result = await checkPaper(request, id);
  assert.deepEqual(result.spot.holds, { checked: 5, unverified: 0 });
  Object.assign(a.balance, { frozen: '10.11', free: '989.89' });
  await assert.rejects(checkPaper(request, id), /Spot frozen/);
});

test('does not infer a market-buy quote at an ambiguous zero-delay ACK', async () => {
  const { request, run, orders } = sample();
  run.request.parameters.orderLatencyMs = 0;
  Object.assign(orders[0], { type: 'MARKET', tif: 'IOC' });
  delete orders[0].price;
  const [a, b] = run.result.account;
  // Both requests share the millisecond of the next print. Whichever
  // price was used for A, B still requires 0.4 × 100 until its first fill.
  for (const o of orders) o.sent = o.due = o.accepted = 1050;
  a.time = b.time = 1050;
  Object.assign(a.balance, { frozen: '10.6155', free: '989.3845' });
  Object.assign(b.balance, { frozen: '50.6155', free: '949.3845' });
  const result = await checkPaper(request, id);
  assert.deepEqual(result.spot.holds, { checked: 3, unverified: 2 });
  Object.assign(b.balance, { frozen: '10.6155', free: '989.3845' });
  await assert.rejects(checkPaper(request, id), /Spot frozen/);
});

test('rejects offsetting realized and unrealized errors even when the net ledger agrees', async () => {
  const { request, run, account, curve } = sample();
  // Only buys occurred. Reclassifying 0.1 of holding losses as a realized
  // gain keeps all reported sums, cash, net position and fees unchanged.
  for (const balance of [account.at(-1).balance, curve.at(-1), run.result.balance]) {
    balance.realized = '0.093998';
    balance.unrealized = '-0.609938';
  }
  await assert.rejects(checkPaper(request, id), /realized/);
});

test('rejects misleading archive, execution and accounting evidence', async () => {
  for (const change of [
    ({ run }) => {
      run.header.mode = 'backtest';
    },
    ({ run }) => {
      run.result.account[0].balance.cash = '999';
    },
    ({ data }) => {
      data[1].received = 1044;
    },
    ({ data }) => {
      data[1].side = 'buy';
    },
    ({ run }) => {
      run.result.account.push(run.result.account.shift());
    },
    ({ orders, account }) => {
      Object.assign(orders[1], {
        quantity: '0.5',
        state: 'CANCELLED',
        reason: 'requested',
        cancelAt: 1150,
        completed: 1110,
      });
      account[2].kind = 'PARTIAL';
    },
    ({ orders }) => {
      Object.assign(orders[0], { tif: 'IOC', price: '100.1' });
    },
    ({ run }) => {
      run.result.balance.realized = '0';
    },
    ({ run }) => {
      run.result.balance.unrealized = '0';
    },
    ({ run }) => {
      run.result.balance.funding = '0.1';
    },
    ({ account }) => {
      account[0].balance.free = '960';
    },
    ({ account }) => {
      account[0].balance.frozen = '10';
    },
    ({ account }) => {
      account[1].balance.heldUnits = '0.4';
    },
    ({ run }) => {
      run.header.started = 1006;
    },
    ({ orders }) => {
      orders[1].state = 'REJECTED';
    },
    ({ orders }) => {
      orders[1].tif = 'FOK';
    },
    ({ orders }) => {
      orders[0].completed = 1070;
    },
    ({ orders }) => {
      orders[0].type = 'STOP';
    },
    ({ orders }) => {
      orders[0].price = '102.01';
    },
    ({ orders }) => {
      orders[0].accepted = 1009;
    },
    ({ run }) => {
      run.result.account.shift();
    },
    ({ run }) => {
      run.result.balance.heldUnits = '0.1';
    },
    ({ fills }) => {
      fills[1].feeAsset = 'Y';
    },
    ({ fills }) => {
      fills[1].fee = '0.00001';
    },
    ({ account }) => {
      account[0].balance.cash = '990';
    },
    ({ curve }) => {
      curve[1].position = '0.3';
    },
    ({ curve }) => {
      curve[1].drawdownPct = '0';
    },
    ({ run }) => {
      run.header.pnl = '-0.51';
    },
    ({ page }) => {
      page.key = 'okx:MARGIN:X-Y';
    },
    ({ data }) => {
      data[1].origin = 'okx:history-trades:0';
    },
    ({ data }) => {
      data[1].received += 101;
    },
    ({ next }) => {
      next.sequence = String(Number.MAX_SAFE_INTEGER);
    },
    ({ curve }) => {
      curve[1].price = '1000';
    },
    ({ curve }) => {
      curve[1].volume = '100';
    },
    ({ data }) => {
      data[2].side = 'buy';
    },
    ({ data }) => {
      data[2].sequence = data[1].sequence;
    },
    ({ fills }) => {
      fills[0].price = '100';
    },
    ({ fills }) => {
      fills[1].price = '99.9';
    },
    ({ fills }) => {
      fills[2].time++;
    },
    ({ fills }) => {
      fills[2].id = 'B1';
    },
    ({ orders }) => {
      orders[0].due = 1040;
    },
    ({ orders }) => {
      orders[0].cancelAt = 1049;
    },
    ({ orders }) => {
      orders[0].price = '100';
    },
    ({ orders }) => {
      orders[1].average = '99';
    },
    ({ orders }) => {
      orders[1].filled = '0.3';
    },
    ({ account }) => {
      account[2].kind = 'PARTIAL';
    },
    ({ run }) => {
      run.request.parameters.participationPct = '19.99';
    },
    ({ run }) => {
      run.request.parameters.maxAgeMs = 49;
    },
    ({ run }) => {
      run.gaps.push({ from: 1050, to: 1100 });
    },
    ({ run }) => {
      run.gaps.push({ from: 1001, to: 1060 });
    },
  ]) {
    const f = sample();
    change(f);
    await assert.rejects(checkPaper(f.request, id), assert.AssertionError, String(change));
  }
});

function sale() {
  const { run, request, curve, orders, fills } = sample();
  orders.length = fills.length = 1;
  Object.assign(orders[0], { side: 'SELL', type: 'MARKET', tif: 'IOC', average: '99.9' });
  delete orders[0].price;
  Object.assign(fills[0], { side: 'SELL', price: '99.9', feeAsset: 'Y', fee: '0.001998' });
  Object.assign(run.request.parameters, { base: '1', cash: '899' });
  const after = {
    position: '0.9',
    realized: '-0.111998',
    unrealized: '-0.9',
    funding: '0',
    frozen: '0',
    heldUnits: '0',
    free: '908.988002',
    margin: '0',
    maintenance: '0',
    cash: '908.988002',
    fees: '0.001998',
    equity: '998.988002',
    pnl: '-1.011998',
  };
  const end = {
    ...after,
    equity: '998.088002',
    pnl: '-1.911998',
    unrealized: '-1.8',
  };
  Object.assign(curve[0], { position: '1', cash: '899' });
  Object.assign(curve[1], after, { drawdownPct: '0.1011998' });
  Object.assign(curve[2], end, { drawdownPct: '0.1911998' });
  Object.assign(run.result.account[0].balance, {
    cash: '899',
    free: '899',
    frozen: '0',
    heldUnits: '0.1',
    position: '1',
  });
  run.result.account = [run.result.account[0], { ...run.result.account[2], balance: after }];
  Object.assign(run.result, { balance: end, maxDrawdownPct: '0.1911998' });
  Object.assign(run.header, {
    orders: 1,
    fills: 1,
    equity: end.equity,
    pnl: end.pnl,
    maxDrawdownPct: '0.1911998',
  });
  return { run, request, orders, fills };
}

test('values an aggressive sale in the quote asset, including the final mark', async () => {
  const { run, request, fills } = sale();
  const proof = await checkPaper(request, id);
  assert.equal(proof.spot.fees, '0.001998');
  assert.equal(proof.spot.netPnl, '-1.911998');
  assert.equal(proof.spot.realized, '-0.111998');
  assert.equal(proof.spot.unrealized, '-1.8');
  run.modelVersion = 'event-book/5';
  assert.equal((await checkPaper(request, id)).spot.costBasis, 'not-checked');
  run.modelVersion = 'event-book/7';
  fills[0].fee = '0.00002';
  await assert.rejects(checkPaper(request, id), assert.AssertionError);
});

test('an IOC partial fill releases the unused inventory before the cancellation receipt', async () => {
  const { run, request, orders } = sale();
  run.request.parameters.participationPct = '10';
  // 1.5 available × 10%, rounded down to one 0.1 lot.
  Object.assign(orders[0], { quantity: '0.4', state: 'CANCELLED', reason: 'immediate_or_cancel' });
  const [ack, part] = run.result.account;
  ack.balance.heldUnits = '0.4';
  part.kind = 'PARTIAL';
  run.result.account.push({
    kind: 'CANCELLED',
    orderId: part.orderId,
    time: part.time,
    reason: 'immediate_or_cancel',
    balance: { ...part.balance },
  });
  const result = await checkPaper(request, id);
  assert.deepEqual(result.spot.holds, { checked: 3, unverified: 0 });
  part.balance.heldUnits = '0.3';
  await assert.rejects(checkPaper(request, id), /Spot held units/);
});

test('distinguishes coalesced quiet spans from missing evidence of a restart', async () => {
  const { run, request, curve, data, page } = sample();
  for (const time of [1300, 1500, 1500, 1700]) {
    const sequence = String(BigInt(data.at(-1).sequence) + 1n);
    data.push({ ...data.at(-1), time, received: time + 5, sequence });
    curve.push({ ...curve.at(-1), time, sequence });
  }
  Object.assign(run.header, { observations: 7, last: 1700, finished: 1750 });
  page.to = 1701;
  run.inputHash = hash(data.slice(1).map((p) => [feed, p]));
  page.gaps[1] = { from: 1700, to: 1701 };
  run.gaps.push({ from: 1100, to: 1700 });
  const proof = await checkPaper(request, id);
  assert.equal(proof.ageBreaks, 3);
  assert.equal(proof.unverifiedIntervals, 1);
  run.gaps[0].from = 1300;
  await assert.rejects(checkPaper(request, id), /Missing stream interruption/);
  run.gaps[0] = { from: 1100, to: 1500 };
  await assert.rejects(checkPaper(request, id), /Missing stream interruption/);
});

test('requires a release after a partial fill and disallows an ineligible aggressor', async () => {
  const { run, request, account, data, orders } = sample();
  Object.assign(orders[1], {
    quantity: '0.5',
    state: 'CANCELLED',
    reason: 'requested',
    cancelAt: 1150,
    completed: 1150,
  });
  account[2].kind = 'PARTIAL';
  Object.assign(run.result.account[1].balance, { free: '939.8', frozen: '60.2' });
  for (const [k, b] of account.entries()) {
    b.balance.free = '939.99';
    b.balance.frozen = ['50', '30', '10'][k];
  }
  const terminal = {
    kind: 'CANCELLED',
    orderId: 'B',
    time: 1150,
    reason: 'requested',
    balance: run.result.balance,
  };
  run.result.account.push(terminal);
  assert.equal((await checkPaper(request, id)).fills, 3);
  terminal.balance = { ...account[2].balance };
  await assert.rejects(checkPaper(request, id), /release/);
  terminal.balance = run.result.balance;
  terminal.time = 1110;
  await assert.rejects(checkPaper(request, id), assert.AssertionError);
  terminal.time = 1150;
  data[3].side = 'buy';
  run.inputHash = hash(data.slice(1).map((p) => [feed, p]));
  await assert.rejects(checkPaper(request, id), /Wrong aggressor/);
});

test('checks a separately archived valuation before the simultaneous trade', async () => {
  const { run, request, curve, data, page, orders, fills } = sample();
  const key = 'okx:SWAP:X-Y-SWAP';
  Object.assign(run.instrument, { key, model: 'future', nativeId: 'X-Y-SWAP', segment: 'SWAP' });
  run.request.window.key = page.key = run.header.key = key;
  const offset = 28799000;
  for (const p of data) {
    p.time += offset;
    p.received += offset;
  }
  for (const p of curve) {
    p.time += offset;
    p.mark = '100.7';
  }
  for (const f of fills) f.time += offset;
  for (const o of orders) for (const k of ['sent', 'accepted', 'due', 'completed']) o[k] += offset;
  for (const row of run.result.account) row.time += offset;
  for (const k of ['started', 'finished', 'first', 'last']) run.header[k] += offset;
  const mark = {
    time: 28740000,
    sequence: '28740000',
    received: 28800011,
    origin: 'okx:history-mark-price-candles',
    price: '100.7',
  };
  const rate = {
    time: 28800000,
    sequence: '28800000',
    received: 28800020,
    origin: 'okx:realizedRate',
    price: '0.00005',
  };
  run.references = [rate];
  run.inputHash = hash([
    ['mark1m', mark],
    ['funding', rate],
    ...data.slice(1).map((p) => [feed, p]),
  ]);
  const gateway = async (path) => {
    const q = new URL(path, 'http://127.0.0.1').searchParams;
    const lane = q.get('feed');
    if (lane === feed)
      return { ...page, next: undefined, items: data, from: 28800000, to: 28800101 };
    if (!lane) return request(path);
    return {
      key,
      feed: lane,
      from: Number(q.get('from')),
      to: Number(q.get('to')),
      gaps: [],
      items: lane === 'funding' ? [rate] : [mark],
    };
  };
  await assert.rejects(checkPaper(gateway, id), /available/);
  mark.received = 28800002;
  await assert.rejects(checkPaper(gateway, id), /available/);
  rate.received = 28800004;
  const proof = await checkPaper(gateway, id);
  assert.equal(proof.referenceInputs, 2);
  assert.equal(proof.spot, undefined);
  curve[0].mark = '101';
  await assert.rejects(checkPaper(gateway, id), assert.AssertionError);
  curve[0].mark = mark.price;
  rate.price = '-0.00005';
  await assert.rejects(checkPaper(gateway, id), /input digest/);
  rate.price = '0.00005';
  run.gaps.push({ from: 28799980, to: 28800000 });
  const earlier = { ...mark, time: 28680000, sequence: '28680000', received: 28799999 };
  run.inputHash = hash([
    ['mark1m', earlier],
    ['mark1m', mark],
    ['funding', rate],
    ...data.slice(1).map((p) => [feed, p]),
  ]);
  await assert.rejects(checkPaper(gateway, id), /unobserved mark prefix/);
});
