import assert from 'node:assert/strict';
import { test } from 'node:test';
import { checkExpiry } from './check-expiry.mjs';

const id = 'bb6fbd04-4295-450e-a920-f69129260573';
const key = 'okx:OPTION:TEST';
const friday = Date.UTC(2026, 11, 11, 8);
const sunday = Date.UTC(2026, 11, 13, 8);

// One 0.01-unit call, premium 0.01 per unit. A final index of 100
// settles a strike of 90 for 0.001 gross; both ordinary fees are 0.000002.
function sample({
  option = 'C',
  expires = friday,
  strike = '90',
  entry = '0.01',
  fee = '0.000002',
  afterEntry = '0.999898',
  outcome = 'exercise',
  net = '0.000998',
  totalFees = '0.000004',
  pnl = '0.000896',
  equity = '1.000896',
} = {}) {
  const time = expires - 60000;
  const final = {
    time: expires,
    sequence: String(expires),
    origin: outcome === 'exercise' ? 'okx:exercised' : 'okx:expired_otm',
    price: '100',
    received: expires + 10,
  };
  const balance = {
    fees: totalFees,
    cash: equity,
    free: equity,
    equity,
    position: '0',
    heldUnits: '0',
    entry: '0',
    frozen: '0',
    margin: '0',
    unrealized: '0',
    funding: '0',
    realized: pnl,
    pnl,
  };
  const report = {
    header: {
      id,
      key,
      mode: 'backtest',
      state: 'complete',
      finished: expires + 3000,
      currency: 'TEST',
      fills: 1,
      pnl,
      equity,
      observations: 1,
    },
    instrument: {
      venue: 'okx',
      segment: 'OPTION',
      base: 'TEST',
      settle: 'TEST',
      faceCurrency: 'TEST',
      key,
      contractType: 'inverse',
      model: 'longOption',
      strike,
      option,
      expires,
      face: '1',
      multiplier: '0.01',
    },
    request: { parameters: { cash: '1', base: '0', makerBps: '1', takerBps: '2' } },
    result: {
      halted: 'settled',
      initialEquity: '1',
      balance,
      orders: [
        {
          id: 'o',
          state: 'FILLED',
          type: 'LIMIT',
          side: 'BUY',
          quantity: '1',
          filled: '1',
          price: entry,
          due: time - 50,
          completed: time,
        },
      ],
      fills: [
        {
          id: 'f',
          orderId: 'o',
          time,
          sequence: '25',
          quantity: '1',
          side: 'BUY',
          price: entry,
          feeAsset: 'TEST',
          fee,
          liquidity: 'taker',
        },
      ],
      account: [
        {
          kind: 'FILLED',
          time,
          fillId: 'f',
          orderId: 'o',
          balance: { cash: afterEntry, position: '1' },
        },
        { time: expires, kind: outcome, amount: net, balance: { ...balance } },
      ],
      curve: [
        { kind: 'market', sequence: '25', time, position: '1' },
        {
          kind: 'settlement',
          time: expires,
          sequence: String(expires),
          equity,
          position: '0',
          fees: totalFees,
          realized: pnl,
          pnl,
        },
      ],
    },
    gaps: [],
    references: [{ ...final }],
  };
  const page = { key, feed: 'delivery', from: expires, to: expires + 1, items: [final], gaps: [] };
  const read = async (path, ...args) => {
    assert.deepEqual(args, []);
    if (path === '/simulations/' + id) return report;
    const query = new URLSearchParams({
      key,
      feed: 'delivery',
      from: expires,
      to: expires + 1,
      limit: 2,
    });
    assert.equal(path, '/markets/events?' + query);
    return page;
  };
  return { read, report, page };
}

test('reconciles an exercised Friday call and a daily put from the archived final index', async () => {
  const call = await checkExpiry(sample().read, id);
  assert.equal(call.netPnl, '0.000896');
  assert.equal(call.receivedAfterMs, 10);
  const put = sample({
    option: 'P',
    expires: sunday,
    strike: '110',
    net: '0.001',
    totalFees: '0.000002',
    pnl: '0.000898',
    equity: '1.000898',
  });
  assert.equal((await checkExpiry(put.read, id)).netPnl, '0.000898');
});

test('enforces the premium and exercise fee caps, including zero exercise for OTM', async () => {
  const small = sample({
    strike: '99.99',
    net: '0.00000093',
    totalFees: '0.00000207',
    pnl: '-0.00010107',
    equity: '0.99989893',
  });
  assert.equal((await checkExpiry(small.read, id)).netSettlement, '0.00000093');
  const expired = sample({
    strike: '110',
    entry: '0.0001',
    fee: '0.00000007',
    afterEntry: '0.99999893',
    outcome: 'expired_otm',
    net: '0',
    totalFees: '0.00000007',
    pnl: '-0.00000107',
    equity: '0.99999893',
  });
  assert.equal((await checkExpiry(expired.read, id)).netSettlement, '0');
});

test('rejects unsettled, conflicting or untraceable outcomes and ledger drift', async () => {
  for (const mutate of [
    ({ report: r }) => (r.header.state = 'stopped'),
    ({ report: r }) => (r.result.halted = ''),
    ({ page: p }) => (p.gaps = [{ from: friday, to: friday + 1 }]),
    ({ page: p }) => (p.items[0].price = '99'),
    ({ report: r, page: p }) => (r.references[0].origin = p.items[0].origin = 'okx:expired_otm'),
    ({ report: r }) => (r.result.fills[0].sequence = '26'),
    ({ report: r }) => (r.result.fills[0].time = friday),
    ({ report: r }) => (r.result.account[0].balance.cash = '1'),
    ({ report: r }) => (r.result.account[1].amount = '0'),
    ({ report: r }) =>
      r.result.account.push({ ...r.result.account.at(-1), kind: 'expired_flat', amount: '0' }),
    ({ report: r }) => (r.result.curve.at(-1).position = '1'),
    ({ report: r }) => (r.result.curve.at(-1).fees = '0'),
    ({ report: r }) => (r.header.equity = '1.000896000000000000000001'),
  ]) {
    const scenario = sample();
    mutate(scenario);
    await assert.rejects(checkExpiry(scenario.read, id), assert.AssertionError);
  }
});
