import { expect, it } from 'vitest';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { controlHandlers } from '@/mocks/control';
import { setControlToken } from './http';
import { fetchRiskLimits } from './risk';
import { fetchContextBackup, restoreContextBackup } from './context';
import { beginReview, fetchContextStatus } from './control';
import { restoreContextResponseSchema } from './schemas';
import { MissingRestoreReceipt, isUnverifiedContext } from './errors';

it('keeps the generation for stop reviews but never treats unresolved persistence as an export', async () => {
  server.use(...controlHandlers({ context: { contextState: 'restore_unverified' } }));
  expect(await fetchContextStatus()).toEqual({ contextState: 'restore_unverified' });
  expect(await beginReview()).toBeTruthy();
  const error = await fetchContextBackup().catch((e) => e);
  expect(isUnverifiedContext(error)).toBe(true);
});

it('does not silently treat an incomplete control response as a verified snapshot', async () => {
  server.use(
    http.get('http://127.0.0.1:8880/control/revision', () => HttpResponse.json({ revision: 'x' })),
  );
  await expect(fetchContextStatus()).rejects.toThrow();
  await expect(beginReview()).rejects.toThrow();
});

it('requires a positive gateway receipt, not any 2xx status text', () => {
  expect(restoreContextResponseSchema.safeParse({ status: 'restored' }).success).toBe(true);
  for (const status of ['accepted', 'error', '', null])
    expect(restoreContextResponseSchema.safeParse({ status }).success).toBe(false);
});

const restoreURL = 'http://127.0.0.1:8880/context/backup';

it.each([
  [202, '{"status":"restored"}'],
  [200, '{"status":"error","status":"restored"}'],
  [200, '{"status":"restored","error":"context_restore_unverified"}'],
  [500, '{"error":"upstream failed"}'],
  [
    500,
    '{"status":"error","error":"context_not_applied","message":"context persistence failed","contextState":"restore_unverified"}',
  ],
  [500, '{"status":"error","error":"context_not_applied"}'],
  [500, '{"status":"error","error":"upstream","error":"context_not_applied","message":"wrong"}'],
] as const)('does not confirm or retry an ambiguous restore %i %s', async (status, response) => {
  const snapshot = { providers: [], lambdas: [], risk: (await fetchRiskLimits()).limits };
  let calls = 0;
  server.use(
    http.post(restoreURL, () => {
      calls++;
      return new HttpResponse(response, {
        status,
        headers: { 'Content-Type': 'application/json' },
      });
    }),
  );
  await expect(restoreContextBackup(snapshot, 'reviewed')).rejects.toBeInstanceOf(
    MissingRestoreReceipt,
  );
  expect(calls).toBe(1);
});

it.each(['context_not_applied', 'context_resume_failed'] as const)(
  'keeps the identified failure %s distinct from a missing restore receipt',
  async (code) => {
    const snapshot = { providers: [], lambdas: [], risk: (await fetchRiskLimits()).limits };
    server.use(...controlHandlers({ restoreFailure: code }));
    setControlToken('test-tab');
    try {
      const before = await beginReview();
      await expect(restoreContextBackup(snapshot, before)).rejects.toMatchObject({
        status: 500,
        payload: { status: 'error', error: code },
      });
      await expect(restoreContextBackup(snapshot, before)).rejects.toMatchObject({ status: 412 });
    } finally {
      setControlToken('');
    }
  },
);

it.each([
  [202, '{"revision":"not-ready","contextState":"ready"}'],
  [200, '{"revision":"no-target","contextState":"change_unverified"}'],
  [200, '{"revision":"contradiction","contextState":"ready","uncertainProviders":["one"]}'],
  [200, '{"revision":"changed","contextState":"restore_unverified","contextState":"ready"}'],
] as const)(
  'does not reuse or clear a pending status on an ambiguous reading %i',
  async (status, body) => {
    server.use(
      http.get('http://127.0.0.1:8880/control/revision', () => new HttpResponse(body, { status })),
    );
    await expect(fetchContextStatus()).rejects.toThrow();
    await expect(beginReview()).rejects.toThrow();
  },
);

it('does not convert an uncertain connection change into an offline restore', async () => {
  const context = { contextState: 'change_unverified' as const, uncertainProviders: ['one'] };
  server.use(...controlHandlers({ context }));
  expect(await fetchContextStatus()).toEqual(context);
  expect(await beginReview()).toBeTruthy();
  const error = await fetchContextBackup().catch((e) => e);
  expect(isUnverifiedContext(error)).toBe(true);
  expect(error).toMatchObject({
    status: 503,
    payload: { error: 'context_change_unverified', details: context },
  });
});
