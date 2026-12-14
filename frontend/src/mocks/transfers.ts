import { http, HttpResponse } from 'msw';
import { journalPage } from './history';
import type {
  TransferImpact,
  TransferIntent,
  TransferProfile,
  TransferReview,
  TransferRecord,
  TransferConfirmation,
} from '@/lib/types';
const api = 'http://127.0.0.1:8880/transfers';
export const transferProfile: TransferProfile = {
  provider: 'fixture',
  venue: 'okx',
  account: '••••0123 / local',
  mode: 'futures',
  spotPermission: 'conditional',
  transferPermission: 'conditional',
  wallets: ['funding', 'trading'],
  routes: [
    { from: 'funding', to: 'trading' },
    { from: 'trading', to: 'funding' },
  ],
  dependents: [
    {
      provider: 'alias',
      id: 'example',
      originId: 'bb6fbd04-4295-450e-a920-f69129260573',
      running: false,
      dryRun: true,
    },
  ],
};
export const transferInput: TransferIntent = {
  provider: 'fixture',
  asset: 'USDT',
  amount: '1.000000000000000001',
  from: 'funding',
  to: 'trading',
};
const now = Date.UTC(2026, 1, 1);
const terms = {
  ...transferInput,
  account: transferProfile.account,
  mode: transferProfile.mode,
  venue: transferProfile.venue,
  dependents: transferProfile.dependents,
  id: '329dd384-68cd-4ade-8402-7796b03bb33f',
  checked: now,
  expires: now + 120000,
  available: '2',
  basis: 'availBal',
};
export const pendingTransfer: TransferRecord = {
  ...terms,
  journalVersion: '3',
  requested: now + 1000,
  updated: now + 1001,
  venueId: '9223372036854775806',
  state: 'pending',
};
const unauthorized = () =>
  HttpResponse.json({ error: 'missing or invalid bearer token' }, { status: 401 });
const valid = (r: Request) => r.headers.get('authorization') === 'Bearer test-tab';
export const transferHandlers = [
  http.get(api + '/status', () => HttpResponse.json({ enabled: true, history: true })),
  http.get(api + '/impact', ({ request }) => {
    if (!valid(request)) return unauthorized();
    const providers = new URL(request.url).searchParams.getAll('provider').sort();
    if (
      !providers.length ||
      new Set(providers).size !== providers.length ||
      providers.some((p) => !p.trim() || p.trim() !== p)
    )
      return HttpResponse.json({ error: 'distinct provider names required' }, { status: 400 });
    const { id, provider, venue, account, from, to, asset, amount } = pendingTransfer;
    return HttpResponse.json({
      providers,
      transfers: providers.includes(provider)
        ? [
            {
              id,
              provider,
              venue,
              account,
              from,
              to,
              asset,
              amount,
              state: 'pending',
              reviewKey: 'b'.repeat(64),
            },
          ]
        : [],
    } satisfies TransferImpact);
  }),
  http.get(api, ({ request }) => {
    if (!valid(request)) return unauthorized();
    const p = new URL(request.url).searchParams;
    const state = p.get('state');
    const rows = [pendingTransfer].filter(
      (row) =>
        (!p.get('provider') || row.provider === p.get('provider')) &&
        (!state || state === 'unresolved' || state === 'pending') &&
        [row.provider, row.account, row.asset, row.id, row.venueId]
          .join(' ')
          .toLowerCase()
          .includes((p.get('q') ?? '').toLowerCase()),
    );
    return journalPage(request, 'transfers', rows);
  }),
  http.get(api + '/:id', ({ request }) =>
    valid(request) ? HttpResponse.json(pendingTransfer) : unauthorized(),
  ),
  http.post(api + '/inspect', ({ request }) =>
    valid(request) ? HttpResponse.json(transferProfile) : unauthorized(),
  ),
  http.post(api + '/review', ({ request }) =>
    valid(request)
      ? HttpResponse.json({ ...terms, proof: 'a'.repeat(64) } satisfies TransferReview)
      : unauthorized(),
  ),
  http.post(api, async ({ request }) => {
    if (!valid(request)) return unauthorized();
    const b = (await request.json()) as TransferConfirmation;
    return b.confirm && b.review?.id === terms.id
      ? HttpResponse.json(pendingTransfer)
      : HttpResponse.json({ error: 'review expired or account changed' }, { status: 409 });
  }),
  http.post(api + '/:id/check', async ({ request }) => {
    if (!valid(request)) return unauthorized();
    const { scope } = (await request.json()) as { scope: string };
    if (scope === 'local') return HttpResponse.json(pendingTransfer);
    if (scope === 'exchange')
      return HttpResponse.json({ ...pendingTransfer, state: 'succeeded', journalVersion: '4' });
    return HttpResponse.json({ error: 'invalid transfer request' }, { status: 400 });
  }),
];
