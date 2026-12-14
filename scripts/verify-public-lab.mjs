// Opt-in public integration against an isolated loopback gateway. No
// provider, strategy mutation, private source bytes, account or live-order endpoints.
import assert from 'node:assert/strict';
import { setTimeout as wait } from 'node:timers/promises';
import { checkReplay, sequence } from './archive-evidence.mjs';
import { verifyBacktest } from './backtest-evidence.mjs';
import { checkBars, readBars } from './check-bars.mjs';
import { checkPrints } from './check-prints.mjs';
import { checkPaper } from './check-paper.mjs';
import { checkExpiry } from './check-expiry.mjs';
import { checkFunding } from './check-funding.mjs';

const command = process.argv[2];
const checks = new Map([
  ['expiry', checkExpiry],
  ['funding', checkFunding],
  ['trace', checkPaper],
  ['bars', checkBars],
  ['prints', checkPrints],
]);
// Only read-only checks accept a different local port. An authenticated
// launch must not send a credential or create a task on another service.
const check = checks.get(command);
const replayOnly = command === 'replay';
const readOnly = !!check || replayOnly;
const port = (replayOnly ? process.argv[7] : check ? process.argv[4] : undefined) ?? '8880';
const origin = port === '80' ? 'http://127.0.0.1' : 'http://127.0.0.1:' + port;
const key = 'binance:SPOT:BTCUSDT';
const example = process.argv[3] === '--limit-once';
const strategy = example ? 'limit-once' : 'momentum';
const selector = example ? 'limit-once:1.0.1' : 'momentum:1.0.2';
const expectedHash = example
  ? 'sha256:264f739aab585b27965f1bf7454287ec9b99943fc1ac145ee04a88472f39632e'
  : 'sha256:3425697a3a0914bdf0d3a3259dd71c767a8df52a8eb2cd1df3ecbe27b1f51521';
const minute = 60_000;
const to = Date.parse('2026-12-12T00:00:00Z');
const token = readOnly ? undefined : process.env.MELTICA_API_AUTH_TOKEN;

async function request(path, data, method = data ? 'POST' : 'GET') {
  if (readOnly) assert.equal(method, 'GET');
  const url = new URL(path, origin);
  assert.equal(url.origin, origin);
  const headers = {};
  if (method !== 'GET' && token) headers.Authorization = 'Bearer ' + token;
  if (data) headers['Content-Type'] = 'application/json';
  const response = await fetch(url, {
    method,
    headers,
    body: JSON.stringify(data),
    redirect: 'error',
    signal: AbortSignal.timeout(90_000),
  });
  if (!response.ok) {
    const { error } = await response.json();
    throw new Error(method + ' ' + path + ' HTTP ' + response.status + ': ' + error);
  }
  return response.headers.get('content-type')?.includes('ndjson')
    ? response.text()
    : response.json();
}

async function task(id) {
  const { jobs } = await request('/markets/jobs');
  const current = jobs.find((entry) => entry.id === id);
  assert.ok(current, 'Job not found; check the gateway session and local inventory: ' + id);
  if (current.state === 'failed') throw new Error(id + ': ' + current.message);
  return current;
}

async function finished(id) {
  const deadline = Date.now() + 300_000;
  do {
    const job = await task(id);
    if (job.finished) return job;
    await wait(500);
  } while (Date.now() < deadline);
  throw new Error('Inspect the running job before retrying: ' + id);
}

function scenario(window, observedAt, pinned, contract) {
  return {
    window,
    observedAt,
    selector: pinned,
    contract,
    seed: 7,
    config: example
      ? { size: '0.002', limit: process.argv[4] }
      : {
          lookback_period: 2,
          order_size: '0.001',
          cooldown: '0s',
          momentum_threshold:
            window.feed === 'aggTrades' ? 0.00001 : window.from === to - 60 * minute ? 0.01 : 0.12,
        },
    parameters: {
      cash: example ? '1000' : '10000',
      base: example ? '0' : '0.1',
      makerBps: '1',
      takerBps: '2',
      halfSpreadBps: '1',
      slippageBps: '1',
      participationPct: '20',
      dataLatencyMs: 100,
      orderLatencyMs: 100,
      maxAgeMs: 10_000,
      leverage: 1,
      maintenanceBps: '40',
      settlementBps: '0',
    },
  };
}

async function report(id, mode, { observedAt, ...expected }) {
  const run = await request('/simulations/' + id);
  const { observations, orders, fills, equity, pnl, maxDrawdownPct, hash } = run.header;
  assert.ok(observations > 0, 'No public observations in ' + id);
  assert.equal(run.header.id, id);
  assert.equal(run.header.mode, mode);
  assert.equal(run.instrument.observedAt, observedAt);
  assert.deepEqual(run.request, expected);
  assert.equal(run.header.feed, expected.window.feed);
  assert.equal(run.header.key, key);
  assert.equal(hash, expectedHash);
  assert.equal(run.header.strategy, strategy);
  assert.equal(run.request.contract, expected.contract);
  assert.equal(run.header.orders, run.result.orders.length);
  assert.equal(run.header.fills, run.result.fills.length);
  console.log({
    id,
    model: run.modelVersion,
    strategy,
    contract: run.request.contract,
    hash,
    input: run.inputHash,
    observations,
    orders,
    fills,
    equity,
    pnl,
    maxDrawdownPct,
    firstFill: run.result.fills[0],
    open: 'http://127.0.0.1:3000/lab?run=' + id,
  });
  if (example) {
    assert.equal(orders, 1, 'Expected exactly one sandbox order');
    const order = run.result.orders[0];
    assert.equal(order.type, 'LIMIT');
    assert.equal(order.side, 'BUY');
    assert.equal(order.tif, 'GTC');
    assert.equal(order.quantity, expected.config.size);
    assert.equal(order.price, expected.config.limit);
  }
  return run;
}

async function history(length, observedAt, contract) {
  const window = { key, feed: '1m', from: to - length * minute, to };
  for (let pass = 0; pass < 2; pass++) {
    const { id } = await request('/markets/history', window);
    const job = await finished(id);
    console.log({ id, state: job.state, written: job.written, pages: job.pages, gaps: job.gaps });
    assert.equal(job.state, 'complete');
    if (pass) assert.equal(job.written, 0, 'Duplicate rows on retry');
  }
  const evidence = await readBars(request, window);
  assert.equal(evidence.proof.pages, 1);
  assert.equal(evidence.rows.length, length);
  console.log({ ...evidence.proof, first: evidence.rows[0], last: evidence.rows.at(-1) });
  const backtest = async (version) => {
    const input = scenario(window, observedAt, version, contract);
    const { id } = await request('/simulations/backtest', input);
    assert.equal((await finished(id)).state, 'complete');
    const run = await report(id, 'backtest', input);
    assert.equal(run.header.state, 'complete');
    assert.equal(run.header.observations, length);
    if (example) {
      // The fixture only observes positive-volume trades, which bars emit at close.
      const firstTrade = evidence.rows.find((bar) => bar.quantity !== '0');
      assert.ok(firstTrade, 'There is no trade callback in this range');
      assert.equal(
        run.result.orders[0].sent,
        firstTrade.time + minute + input.parameters.dataLatencyMs,
      );
    }
    return run;
  };
  const first = await backtest(selector);
  const second = await backtest(strategy + '@' + first.header.hash);
  assert.notEqual(second.header.id, first.header.id, 'Two distinct runs are required');
  assert.ok(
    first.inputHash && first.header.fills > 0,
    'No simulated fill. Check the order and market in the report.',
  );
  assert.equal(second.inputHash, first.inputHash);
  assert.deepEqual(second.result, first.result);
  assert.equal(second.logCount, first.logCount);
  assert.deepEqual(second.logs, first.logs);
  const proof = verifyBacktest(first, evidence);
  assert.deepEqual(verifyBacktest(second, evidence).spot, proof.spot);
  console.log(proof);
  console.log('Replay, ledger, orders, fills, log count and retained log lines agree.', {
    logCount: first.logCount,
    retained: first.logs.length,
  });
}

async function live(mode, observedAt, contract) {
  const paper = mode === 'paper';
  const series = { key, feed: 'aggTrades' };
  const payload = paper
    ? scenario({ ...series, from: 0, to: 0 }, observedAt, strategy + '@' + expectedHash, contract)
    : series;
  const { id } = await request(paper ? '/simulations/paper' : '/markets/record', payload);
  assert.match(id, /^[\da-f-]{36}$/i);
  console.log({ mode, id, key });
  const stop = new AbortController();
  const interrupt = () => stop.abort();
  process.once('SIGINT', interrupt);
  try {
    await wait(30_000, undefined, { signal: stop.signal });
  } finally {
    process.off('SIGINT', interrupt);
    if (!(await task(id)).finished) await request('/markets/jobs/' + id, undefined, 'DELETE');
  }
  const job = await finished(id);
  const { state, received, written, reconnects, repairs, latest, gaps, message } = job;
  console.log({ state, received, written, reconnects, repairs, latest, gaps, message });
  assert.equal(state, 'stopped');
  assert.ok(
    received > 0 && latest,
    'No public trade received; this is not a successful live test.',
  );
  if (paper) {
    const run = await report(id, 'paper', payload);
    assert.equal(run.header.state, 'stopped');
    assert.ok(
      run.header.orders > 0 && run.header.fills > 0,
      'Public data arrived but no simulated fill was verified.',
    );
    return;
  }
  const query = new URLSearchParams({ ...series, from: latest.time, to: latest.time + 1 });
  const stored = await request('/markets/events?' + query + '&limit=50000');
  assert.ok(stored.items.some((p) => p.sequence === latest.sequence && p.price === latest.price));
  console.log({ storedSequence: latest.sequence, boundaryGaps: stored.gaps });
  return job;
}

// Compare the proven interior only. Both captures can end in a
// millisecond shared with more trades that have not arrived yet.
async function resumeCapture(observedAt) {
  const first = await live('capture', observedAt);
  await wait(5_000);
  const second = await live('capture', observedAt);
  assert.ok(second.latest.time > first.latest.time, 'The stream did not advance');
  const window = { key, feed: 'aggTrades', from: first.latest.time, to: second.latest.time };
  // A continuous sequence across a quiet restart proves only T+1 onward.
  // Verify the first segment's last millisecond separately; a skipped trade
  // ID is not a prerequisite for this boundary check.
  const boundary = { ...window, to: window.from + 1 };
  const lookup = await request('/markets/history', boundary);
  const verified = await finished(lookup.id);
  console.log({ boundary, state: verified.state, written: verified.written, gaps: verified.gaps });
  assert.equal(verified.state, 'complete', 'The opening millisecond is still unverified');
  let fromSequence,
    lastSequence,
    foundEdge = false;
  const proof = await checkReplay(request, window, (point) => {
    if (lastSequence !== undefined)
      assert.equal(sequence(point.sequence), sequence(lastSequence) + 1n);
    fromSequence ??= point.sequence;
    lastSequence = point.sequence;
    if (point.sequence === first.latest.sequence) foundEdge = true;
  });
  console.log({ ...proof, repairs: second.repairs, fromSequence, lastSequence });
  assert.equal(proof.pages, 1, 'Archive needs more than one page; inspect it in the console.');
  assert.deepEqual(
    proof.archiveGaps,
    [],
    'Incomplete interval; check availability before backtesting.',
  );
  assert.equal(proof.archived, proof.replayed);
  assert.ok(foundEdge, 'Missing the last trade of the first capture');
}

async function run() {
  if (readOnly && (!/^[1-9]\d{0,4}$/.test(port) || Number(port) > 65535))
    throw new Error('Expected a local TCP port');
  if (replayOnly && (process.argv.length === 7 || process.argv.length === 8)) {
    const [instrument, feed, start, end] = process.argv.slice(3);
    const from = Number(start),
      to = Number(end);
    if (
      !/^[1-9]\d*$/.test(start) ||
      !/^[1-9]\d*$/.test(end) ||
      !Number.isSafeInteger(from) ||
      !Number.isSafeInteger(to) ||
      to <= from
    )
      throw new Error('Expected increasing UTC millisecond boundaries');
    return console.log(await checkReplay(request, { key: instrument, feed, from, to }));
  }
  if (check && (process.argv.length === 4 || process.argv.length === 5)) {
    return console.log(await check(request, process.argv[3]));
  }
  const launch = ['history', 'month', 'paper'].includes(command);
  const plain = process.argv.length === 3 && (launch || command === 'capture');
  if (!plain && !(launch && example && process.argv.length === 5))
    throw new Error(
      'Usage: node scripts/verify-public-lab.mjs (history|month|paper) [--limit-once <price>], capture, replay <key> <feed> <from-ms> <to-ms> [local-port] or (bars|prints|funding|expiry|trace) <run-id> [local-port]',
    );
  if (example && (!/^\d+(?:\.\d{1,24})?$/.test(process.argv[4]) || !/[1-9]/.test(process.argv[4])))
    throw new Error('Expected a positive decimal USDT price for the simulated limit');
  let contract;
  if (launch) {
    const module = await request('/strategies/modules/' + encodeURIComponent(selector));
    assert.equal(module.name, strategy);
    assert.equal(
      module.selectedRevisionHash,
      expectedHash,
      'Register the documented source revision and refresh the strategy library before running.',
    );
    // The sample Git manifest declares 1; a direct local upload declares 2.
    // Always bind the observed API and never fall back to another revision.
    contract = module.contract;
    if (example) assert.ok(contract === 1 || contract === 2, 'Unexpected fixture API');
    else assert.equal(contract, 1, 'Expected the original script API');
  }
  const { count } = await request('/markets/discover', { venue: 'binance', segment: 'SPOT' });
  const item = await request('/markets/instrument?' + new URLSearchParams({ key }));
  assert.equal(item.key, key);
  console.log({ count, key, observedAt: item.observedAt, model: item.model });
  if (command === 'capture') return resumeCapture(item.observedAt);
  if (command === 'paper') return live(command, item.observedAt, contract);
  return history(command === 'month' ? 43_200 : 60, item.observedAt, contract);
}

run().catch((error) => {
  console.error(error.message.slice(0, 1000));
  process.exitCode = 1;
});
