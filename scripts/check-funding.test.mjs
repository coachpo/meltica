import { test } from 'node:test';
import assert from 'node:assert/strict';
import { checkFunding } from './check-funding.mjs';

const id = 'bb6fbd04-4295-450e-a920-f69129260573';
const key = 'okx:SWAP:TEST-USD-SWAP';

// 0.1 × 100 USD at 100 is 0.1 TEST. At 125 it is 0.08 TEST.
// Fee 0.00002 plus funding 0.000008 leaves 0.019972 of the 0.02 gain.
function sample() {
  const balance = {
    cash: '0.999972',
    equity: '1.019972',
    position: '0.1',
    pnl: '0.019972',
    funding: '-0.000008',
    realized: '-0.000028',
    fees: '0.00002',
  };
  const rate = { time: 120000, price: '0.0001', sequence: '2', origin: 'okx:realizedRate' };
  const mark = {
    time: 60000,
    price: '125',
    sequence: '1',
    origin: 'okx:history-mark-price-candles',
  };
  const report = {
    header: {
      id,
      mode: 'backtest',
      key,
      finished: 120100,
      state: 'complete',
      currency: 'TEST',
      pnl: balance.pnl,
      equity: balance.equity,
    },
    instrument: {
      venue: 'okx',
      segment: 'SWAP',
      key,
      contractType: 'inverse',
      base: 'TEST',
      quote: 'USD',
      faceCurrency: 'USD',
      settle: 'TEST',
      face: '100',
      multiplier: '1',
    },
    result: {
      fills: [
        {
          time: 100000,
          sequence: '9',
          quantity: '0.1',
          price: '100',
          feeAsset: 'TEST',
          fee: '0.00002',
          liquidity: 'taker',
          side: 'BUY',
          id: 'fill-1',
        },
      ],
      curve: [
        { kind: 'market', time: 100000, sequence: '9', funding: '0' },
        { kind: 'funding', time: 120000, mark: '125', ...balance },
      ],
      account: [{ kind: 'funding', time: 120000, amount: '-0.000008', balance }],
      balance,
    },
    gaps: [],
    references: [{ ...rate }],
    request: { parameters: { cash: '1', takerBps: '2' } },
  };
  const read = async (path) => {
    if (path === '/simulations/' + id) return report;
    const query = new URL(path, 'http://127.0.0.1').searchParams;
    const feed = query.get('feed');
    assert.equal(query.get('key'), key);
    assert(['funding', 'mark1m'].includes(feed));
    return { key, feed, gaps: [], items: [feed === 'funding' ? rate : mark] };
  };
  return { report, read, rate, mark };
}

test('reconciles inverse margin in the base currency, not the quote', async () => {
  const { read } = sample();
  const result = await checkFunding(read, id);
  assert.equal(result.netFunding, '-0.000008');
  assert.equal(result.finalEquity, '1.019972');
  assert.equal(result.settle, 'TEST');
});

test('rejects a wrong archive rate, valuation, position, fee or ambiguous sample', async () => {
  for (const change of [
    ({ rate }) => {
      rate.price = '0.0002';
    },
    ({ mark }) => {
      mark.price = '122';
    },
    ({ report: r }) => {
      r.result.fills[0].fee = '0';
    },
    ({ report: r }) => {
      r.result.balance.position = '0';
    },
    ({ report: r }) => {
      r.instrument.settle = 'USD';
    },
    ({ report: r }) => {
      r.references = [];
    },
    ({ report: r }) => {
      r.result.fills.push(r.result.fills[0]);
    },
  ]) {
    const scenario = sample();
    change(scenario);
    await assert.rejects(checkFunding(scenario.read, id), assert.AssertionError);
  }
});

test('a short receives the same assessment despite losing value on the mark', async () => {
  const { report, read } = sample();
  const b = report.result;
  b.fills[0].side = 'SELL';
  // Funding +0.000008 less fee 0.00002, and a 0.02 unrealized loss.
  Object.assign(b.balance, {
    cash: '0.999988',
    equity: '0.979988',
    position: '-0.1',
    pnl: '-0.020012',
    funding: '0.000008',
    realized: '-0.000012',
  });
  b.account[0].amount = b.balance.funding;
  Object.assign(b.curve[1], b.balance);
  report.header.equity = b.balance.equity;
  report.header.pnl = b.balance.pnl;
  const result = await checkFunding(read, id);
  assert.equal(result.netFunding, '0.000008');
  assert.equal(result.finalEquity, '0.979988');
});

test('keeps reciprocal notional until the final report scale for event-book/7', async () => {
  const { report, read, rate, mark } = sample();
  const b = report.result;
  // 10 / 30 - 10 / 60 = 1/6. Rounding each reciprocal to 24 places
  // before subtracting yields a different final unit.
  const quantity = '0.1';
  const reconcile = (pnl) => {
    Object.assign(b.balance, {
      position: quantity,
      cash: '1',
      equity: '1' + pnl.slice(1),
      pnl,
      fees: '0',
      realized: '0',
      funding: '0',
    });
    b.account[0].amount = '0';
    Object.assign(b.curve[1], b.balance, { mark: '60' });
    Object.assign(report.header, { equity: b.balance.equity, pnl });
  };
  report.modelVersion = 'event-book/7';
  report.request.parameters.takerBps = '0';
  rate.price = report.references[0].price = '0';
  mark.price = '60';
  Object.assign(b.fills[0], { price: '30', fee: '0' });
  reconcile('0.166666666666666666666667');
  assert.equal((await checkFunding(read, id)).netPnl, b.balance.pnl);
  reconcile('0.166666666666666666666666');
  await assert.rejects(checkFunding(read, id), assert.AssertionError);
  report.modelVersion = 'event-book/6';
  assert.equal((await checkFunding(read, id)).netPnl, b.balance.pnl);
});
