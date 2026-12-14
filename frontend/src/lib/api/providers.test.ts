import { afterEach, expect, it } from 'vitest';
import { http, HttpResponse } from 'msw';
import { server } from '@/mocks/server';
import { MissingOperationReceipt } from './errors';
import {
  createProvider,
  deleteProvider,
  fetchProvider,
  fetchProviders,
  startProvider,
  stopProvider,
  updateProvider,
} from './providers';
import { setControlToken } from './http';
import type { Provider, ProviderRequest, ProviderDetail } from '@/lib/types';

const root = 'http://127.0.0.1:8880/providers';
const name = 'stay-local';
const owner = { id: 'a', originId: 'e4d24b96-9cea-4a2d-b1ab-b15591fff15b' };
const adapter = {
  identifier: 'okx',
  displayName: 'OKX',
  venue: 'okx',
  capabilities: [],
  settingsSchema: [],
};
const provider: Provider = {
  name,
  identifier: 'okx',
  adapter: 'okx',
  revision: 'before',
  status: 'running',
  running: true,
  pendingStop: false,
  credentialsConfigured: true,
  executionReady: false,
  baseline: false,
  instrumentCount: 0,
  settings: { public: 'preserved' },
  dependentInstanceCount: 1,
  dependentInstances: [owner.id],
};
const target = { provider, dependents: [owner] };
const stopped: ProviderDetail = {
  ...provider,
  adapter,
  running: false,
  status: 'stopped',
  instruments: [],
};
const payload: ProviderRequest = {
  name,
  adapter: { identifier: adapter.identifier, config: { depth: 200 } },
  enabled: false,
};
afterEach(() => setControlToken(''));

it('does not use a wrong connection, mismatched adapter or contradictory dependency list as a review', async () => {
  let body: object;
  server.use(
    http.get(root + '/' + name, () => HttpResponse.json(body)),
    http.get(root, () => HttpResponse.json(body)),
  );
  for (const patch of [
    { name: 'other' },
    { adapter: { ...adapter, identifier: 'binance' } },
    { instrumentCount: 2 },
    { executionReady: true },
    { running: true },
    { dependentInstanceCount: 0 },
    { dependentInstances: ['a', 'a'], dependentInstanceCount: 2 },
  ]) {
    body = { ...stopped, ...patch };
    await expect(fetchProvider(name)).rejects.toThrow();
  }
  body = { providers: [provider, provider] };
  await expect(fetchProviders()).rejects.toThrow();
  body = { providers: [{ ...provider, adapter: 'binance' }] };
  await expect(fetchProviders()).rejects.toThrow();
  body = {
    ...stopped,
    instrumentCount: 1,
    instruments: [
      {
        symbol: 'BTC-USDT',
        type: 'Spot',
        baseCurrency: 'BTC',
        quoteCurrency: 'USDT',
        venue: 'okx',
      },
    ],
  };
  await expect(fetchProvider(name)).rejects.toThrow();
  body = { ...body, instrumentRevision: 'e2d4d7c1-a6d5-4345-8de6-363f55f49bd1' };
  await expect(fetchProvider(name)).resolves.toMatchObject({ instrumentCount: 1 });
});

it('confirms creation only for the reviewed public settings and the expected asynchronous step', async () => {
  let status = 202;
  let change: object = {};
  const request = {
    ...payload,
    adapter: {
      identifier: 'okx',
      config: {
        ...payload.adapter.config,
        header: '  abc  ',
        empty: ' ',
        nested: ['a', '', {}, false],
      },
    },
  };
  const response = {
    ...stopped,
    settings: { depth: 200, header: 'abc', nested: ['a', false] },
    revision: 'new',
    status: 'pending',
    dependentInstanceCount: 0,
    dependentInstances: [],
    credentialsConfigured: false,
  };
  const sent: unknown[] = [];
  server.use(
    http.post(root, async ({ request }) => {
      sent.push(await request.json());
      return HttpResponse.json(
        { ...response, ...change },
        { status, headers: { Location: '/providers/' + name } },
      );
    }),
  );
  await expect(createProvider(request)).resolves.toEqual(response);
  expect(sent).toEqual([request]);
  for (change of [
    { status: 'starting' },
    { name: 'other' },
    { credentialsConfigured: true },
    { settings: { ...response.settings, depth: 199 } },
    { identifier: 'binance', adapter: { ...adapter, identifier: 'binance' } },
    { pendingStop: true },
  ]) {
    await expect(createProvider(request)).rejects.toBeInstanceOf(MissingOperationReceipt);
  }
  change = { status: 'starting' };
  const enabled = { ...request, enabled: true };
  await expect(createProvider(enabled)).resolves.toMatchObject({
    status: 'starting',
    running: false,
  });
  status = 200;
  await expect(createProvider(enabled)).rejects.toBeInstanceOf(MissingOperationReceipt);
  expect(sent).toHaveLength(9);
  status = 202;
  change = {
    error: 'provider_start_incomplete',
    details: { providerChange: { stage: 'startup' } },
  };
  await expect(createProvider(request)).rejects.toBeInstanceOf(MissingOperationReceipt);
  expect(sent).toHaveLength(10);
});

it('binds settings to the current generation, redaction and credential intent', async () => {
  let next: object = {};
  const applied = { ...stopped, revision: 'after', settings: { depth: 200 } };
  const sent: unknown[] = [];
  setControlToken('operator');
  server.use(
    http.put(root + '/' + name, async ({ request }) => {
      sent.push([
        request.headers.get('authorization'),
        request.headers.get('X-Meltica-Revision'),
        await request.json(),
      ]);
      return HttpResponse.json({ ...applied, ...next });
    }),
  );
  const save = (body: ProviderRequest = payload) => updateProvider(target, body, 'review');
  await expect(save()).resolves.toEqual(applied);
  expect(sent).toEqual([['Bearer operator', 'review', payload]]);
  for (next of [
    { name: 'stray' },
    { revision: 'before' },
    { settings: { depth: '200' } },
    { credentialsConfigured: false },
    { dependentInstances: [], dependentInstanceCount: 0 },
    { status: 'running', running: true },
  ]) {
    await expect(save()).rejects.toBeInstanceOf(MissingOperationReceipt);
  }
  next = { credentialsConfigured: false };
  await expect(save({ ...payload, clearCredentials: true })).resolves.toMatchObject(next);
  const reset = {
    ...payload,
    clearCredentials: true,
    adapter: {
      identifier: 'okx',
      config: { depth: 200, api_key: 'one', api_secret: 'two', passphrase: 'three' },
    },
  };
  await expect(save(reset)).rejects.toBeInstanceOf(MissingOperationReceipt);
  next = {};
  await expect(save(reset)).resolves.toEqual(applied);
});

it('matches the action, target, original settings and deletion receipt without replay', async () => {
  let status = 200;
  let result: object = stopped;
  const sent: string[] = [];
  const reply = async ({ request }: { request: Request }) => {
    expect(await request.text()).toBe('');
    sent.push(
      [
        request.method,
        new URL(request.url).pathname,
        request.headers.get('X-Meltica-Revision'),
      ].join(' '),
    );
    return status === 204
      ? new HttpResponse(null, { status })
      : HttpResponse.json(result, { status });
  };
  server.use(
    http.post(root + '/' + name + '/stop', reply),
    http.post(root + '/' + name + '/start', reply),
    http.delete(root + '/' + name, reply),
  );
  const stop = () => stopProvider(target, 'rev1');
  const start = () =>
    startProvider(
      { ...target, provider: { ...provider, running: false, status: 'stopped' } },
      'rev2',
    );
  await expect(stop()).resolves.toEqual(stopped);
  result = { ...stopped, revision: 'wrong' };
  await expect(stop()).rejects.toBeInstanceOf(MissingOperationReceipt);
  result = { ...stopped, status: 'starting' };
  await expect(stop()).rejects.toBeInstanceOf(MissingOperationReceipt);
  await expect(start()).rejects.toBeInstanceOf(MissingOperationReceipt);
  status = 202;
  await expect(start()).resolves.toMatchObject({ status: 'starting' });
  result = { ...stopped, status: 'starting', credentialsConfigured: false };
  await expect(start()).rejects.toBeInstanceOf(MissingOperationReceipt);
  status = 204;
  const remove = () => deleteProvider(name, 'rev3');
  await expect(remove()).rejects.toBeInstanceOf(MissingOperationReceipt);
  status = 200;
  for (result of [{}, { name: 'other', status: 'removed' }, { name, status: 'ok' }])
    await expect(remove()).rejects.toBeInstanceOf(MissingOperationReceipt);
  result = { name, status: 'removed' };
  await expect(remove()).resolves.toBeUndefined();
  expect(sent).toEqual([
    ...Array(3).fill('POST /providers/' + name + '/stop rev1'),
    ...Array(3).fill('POST /providers/' + name + '/start rev2'),
    ...Array(5).fill('DELETE /providers/' + name + ' rev3'),
  ]);
});

it('reports partial effects only for the correct action, generation and instance owners', async () => {
  const progress = {
    stage: 'dependents',
    name,
    identifier: 'okx',
    revision: 'before',
    status: 'running',
    pendingStop: false,
    dependents: [{ ...owner, attempted: true, running: false, pendingStop: true }],
  };
  let details: object = { contextState: 'ready', providerChange: progress };
  let code = 'provider_stop_incomplete',
    status = 409;
  const reply = () =>
    HttpResponse.json(
      { status: 'error', error: code, message: 'check state', details },
      { status },
    );
  server.use(http.post(root + '/' + name + '/stop', reply), http.put(root + '/' + name, reply));
  const stop = () => stopProvider(target, 'rev');
  await expect(stop()).rejects.toMatchObject({
    name: 'ProviderProgressError',
    change: progress,
    status: 409,
  });
  for (const change of [
    { name: 'other' },
    { revision: 'new' },
    { stage: 'startup' },
    { status: 'stopped' },
    { dependents: [{ ...progress.dependents[0], attempted: false }] },
    { dependents: [{ ...progress.dependents[0], pendingStop: false }] },
    { stage: 'disconnect' },
    {
      stage: 'disconnect',
      status: 'stopped',
      dependents: [{ ...progress.dependents[0], running: true, pendingStop: false }],
    },
    { dependents: [] },
    {
      dependents: [{ ...progress.dependents[0], originId: '04163bc8-e63d-4223-94c7-122c79e2030a' }],
    },
  ]) {
    details = { contextState: 'ready', providerChange: { ...progress, ...change } };
    await expect(stop()).rejects.toBeInstanceOf(MissingOperationReceipt);
  }
  details = {
    contextState: 'ready',
    providerChange: {
      ...progress,
      stage: 'disconnect',
      status: 'stopped',
      pendingStop: true,
      dependents: [{ ...progress.dependents[0], pendingStop: false }],
    },
  };
  await expect(stop()).rejects.toMatchObject({
    name: 'ProviderProgressError',
    change: { stage: 'disconnect', pendingStop: true },
  });
  const startup = {
    ...progress,
    stage: 'startup',
    revision: 'new',
    status: 'stopped',
    dependents: [],
  };
  const update = () => updateProvider(target, { ...payload, enabled: true }, 'rev');
  details = { contextState: 'ready', providerChange: startup };
  code = 'provider_start_incomplete';
  await expect(update()).rejects.toMatchObject({
    name: 'ProviderProgressError',
    change: startup,
    status: 409,
  });
  code = 'context_change_unverified';
  status = 503;
  details = {
    contextState: 'change_unverified',
    uncertainProviders: [name],
    providerChange: startup,
  };
  await expect(update()).rejects.toMatchObject({
    name: 'ProviderProgressError',
    change: startup,
    status: 503,
  });
  details = {
    contextState: 'change_unverified',
    uncertainProviders: ['other'],
    providerChange: startup,
  };
  await expect(update()).rejects.toMatchObject({
    name: 'ApiError',
    status: 503,
    payload: { error: code },
  });
  code = 'context_restore_unverified';
  details = { contextState: 'restore_unverified', providerChange: startup };
  await expect(update()).rejects.toMatchObject({
    name: 'ApiError',
    status: 503,
    payload: { error: code },
  });
  code = 'context_change_unverified';
  details = {
    contextState: 'change_unverified',
    uncertainProviders: [name],
    providerChange: { ...startup, name: 'other' },
  };
  await expect(update()).rejects.toMatchObject({
    name: 'ApiError',
    status: 503,
    payload: { error: code },
  });
});
