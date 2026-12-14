import { it, expect, afterEach } from 'vitest';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { transferInput, pendingTransfer, transferProfile } from '@/mocks/transfers';
import { setControlToken } from './http';
import { deleteProvider } from './providers';
import { restoreContextBackup } from './context';
import { fetchRiskLimits } from './risk';
import { MissingOperationReceipt, MissingRestoreReceipt } from './errors';
import {
  transferStatus,
  fetchTransferImpact,
  listTransfers,
  getTransfer,
  inspectAccount,
  reviewTransfer,
  submitTransfer,
  checkTransfer,
} from './transfers';

afterEach(() => setControlToken(''));
it('never confuses public availability with account or transfer permissions', async () => {
  expect((await transferStatus()).enabled).toBe(true);
  await expect(listTransfers()).rejects.toMatchObject({ status: 401 });
  await expect(inspectAccount('fixture')).rejects.toMatchObject({ status: 401 });
  setControlToken('test-tab');
  expect(await inspectAccount('fixture')).toEqual(transferProfile);
  const review = await reviewTransfer(transferInput);
  expect(review.dependents).toEqual(transferProfile.dependents);
  expect(review.amount).toBe('1.000000000000000001');
  const r = await submitTransfer({ review, confirm: true });
  expect(r).toEqual(pendingTransfer);
  expect(r.venueId).toBe('9223372036854775806');
  expect(await getTransfer(r.id)).toEqual(r);
  expect((await listTransfers()).transfers).toEqual([r]);
  expect((await listTransfers({ state: 'unresolved', q: 'usdt' })).transfers).toEqual([r]);
  expect((await listTransfers({ state: 'succeeded' })).transfers).toEqual([]);
  expect(await listTransfers({ offset: 25 })).toMatchObject({
    transfers: [],
    more: false,
    offset: 25,
  });
  // A stale local approval does not become an authenticated exchange read.
  expect(
    (
      await checkTransfer({
        ...r,
        code: 'awaiting_dispatch',
        state: 'unknown',
        venueId: undefined,
        journalVersion: '1',
      })
    ).state,
  ).toBe('pending');
  expect((await checkTransfer(r)).state).toBe('succeeded');
  setControlToken('');
  await expect(getTransfer(r.id)).rejects.toMatchObject({ status: 401 });
});
it('rejects swapped targets, unknown transaction IDs and contradictory success', async () => {
  setControlToken('test-tab');
  await expect(reviewTransfer({ ...transferInput, amount: '1.0' })).rejects.toThrow();
  await expect(getTransfer('invalid')).rejects.toThrow();
  server.use(
    http.post('http://127.0.0.1:8880/transfers/:id/check', () =>
      HttpResponse.json({ ...pendingTransfer, state: 'succeeded', venueId: '123' }),
    ),
  );
  await expect(checkTransfer(pendingTransfer)).rejects.toThrow();
  server.use(
    http.get('http://127.0.0.1:8880/transfers/:id', () =>
      HttpResponse.json({ ...pendingTransfer, state: 'succeeded', venueId: undefined }),
    ),
  );
  await expect(getTransfer(pendingTransfer.id)).rejects.toThrow();
});

it('binds every submitted field, exact receipt code, success status and journal generation', async () => {
  setControlToken('test-tab');
  const site = 'http://127.0.0.1:8880/transfers';
  const review = await reviewTransfer(transferInput);
  let patch: object = {},
    status = 200;
  const reply = () => HttpResponse.json({ ...pendingTransfer, ...patch }, { status });
  server.use(
    http.post(site, reply),
    http.post(site + '/:id/check', reply),
    http.get(site + '/:id', reply),
  );
  const submit = () => submitTransfer({ review, confirm: true });
  await expect(submit()).resolves.toEqual(pendingTransfer);
  for (patch of [
    { mode: 'spot' },
    { available: '3' },
    { basis: 'maxTransferable' },
    { expires: review.expires + 1 },
    { checked: review.checked + 1 },
    { dependents: [] },
    { dependents: [{ ...review.dependents[0], originId: '30529d2a-0c1a-4066-8dbc-7ff037ccf5b2' }] },
    { dependents: [{ ...review.dependents[0], running: true }] },
    { error: 'different target' },
    { proof: review.proof },
    { journalVersion: undefined },
    { journalVersion: 3 },
    { state: 'succeeded', code: 'not_sent' },
    { state: 'succeeded', code: 'result_not_persisted' },
  ]) {
    await expect(submit()).rejects.toThrow();
    await expect(checkTransfer(pendingTransfer)).rejects.toThrow();
  }
  patch = {};
  status = 202;
  await expect(submit()).rejects.toThrow();
  await expect(getTransfer(review.id)).rejects.toThrow();
  status = 200;
  for (patch of [
    { requested: pendingTransfer.requested + 1 },
    { venueId: undefined },
    { journalVersion: '2' },
    { state: 'succeeded' },
  ]) {
    await expect(checkTransfer(pendingTransfer)).rejects.toThrow();
  }
  patch = { state: 'succeeded', journalVersion: '4' };
  await expect(checkTransfer(pendingTransfer)).resolves.toMatchObject(patch);
});

const root = 'http://127.0.0.1:8880';
const protectedImpact = root + '/transfers/impact';
it('requires authenticated, complete transfer impact for the exact requested aliases', async () => {
  await expect(fetchTransferImpact(['fixture'])).rejects.toMatchObject({ status: 401 });
  setControlToken('test-tab');
  const requested = ['账户 & 2', 'fixture', 'Desk, test'];
  const impact = await fetchTransferImpact(requested);
  expect(impact.providers).toEqual([...requested].sort());
  expect(impact.transfers).toHaveLength(1);
  const [record] = impact.transfers;
  expect(record.id).toBe(pendingTransfer.id);
  expect(record.amount).toBe(pendingTransfer.amount);
  expect((await fetchTransferImpact(['other'])).transfers).toHaveLength(0);
  let reply: unknown;
  server.use(http.get(protectedImpact, () => HttpResponse.json(reply as object)));
  for (reply of [
    { ...impact, providers: ['fixture', 'fixture', requested[0]] },
    { ...impact, providers: ['fixture', 'other', requested[0]] },
    { ...impact, providers: ['fixture'] },
    { ...impact, more: true },
    { ...impact, error: 'incomplete' },
    { ...impact, transfers: [record, record] },
    { ...impact, transfers: [record, { ...record, id: '06f95406-3a8b-413f-ae36-e38c7608767a' }] },
    ...[
      { id: 'missing' },
      { provider: 'other' },
      { from: record.to },
      { state: 'succeeded' },
      { amount: '0.0' },
      { reviewKey: undefined },
      { reviewKey: 'wrong' },
      { proof: 'not a review' },
    ].map((patch) => ({ ...impact, transfers: [{ ...record, ...patch }] })),
  ])
    await expect(fetchTransferImpact(requested)).rejects.toThrow();
  server.use(
    http.get(root + '/transfers/status', () =>
      HttpResponse.json({ enabled: true, history: false }),
    ),
  );
  await expect(transferStatus()).rejects.toThrow();
});

it('attaches transfer acknowledgements only to the reviewed connection change, not the snapshot', async () => {
  const snapshot = { providers: [], lambdas: [], risk: (await fetchRiskLimits()).limits };
  const seen: string[] = [];
  let response: object = {
    status: 'error',
    error: 'transfer_review_unavailable',
    message: 'local journal is unavailable',
  };
  server.use(
    http.delete(root + '/providers/fixture', ({ request }) => {
      seen.push(request.headers.get('x-meltica-transfer-review') ?? '');
      return HttpResponse.json(response, { status: 503 });
    }),
    http.post(root + '/context/backup', async ({ request }) => {
      seen.push(request.headers.get('x-meltica-transfer-review') ?? '');
      expect(await request.json()).toEqual(snapshot);
      return HttpResponse.json(response, { status: 503 });
    }),
  );
  const remove = () => deleteProvider('fixture', 'rev1', 'none');
  const restore = () => restoreContextBackup(snapshot, 'rev1', 'a'.repeat(64));
  for (const submit of [remove, restore])
    await expect(submit()).rejects.toMatchObject({
      status: 503,
      payload: { error: 'transfer_review_unavailable' },
    });
  for (response of [
    { status: 'error', error: 'transfer_review_unavailable' },
    { status: 'unknown', error: 'transfer_review_unavailable', message: 'cannot read journal' },
    {
      status: 'error',
      error: 'transfer_review_unavailable',
      message: 'cannot read journal',
      details: { contextState: 'restore_unverified' },
    },
    {
      status: 'error',
      error: 'transfer_review_unavailable',
      message: 'cannot read journal',
      restored: true,
    },
  ]) {
    await expect(remove()).rejects.toBeInstanceOf(MissingOperationReceipt);
    await expect(restore()).rejects.toBeInstanceOf(MissingRestoreReceipt);
  }
  expect(seen).toEqual(
    Array(5)
      .fill(['none', 'a'.repeat(64)])
      .flat(),
  );
});
