import { z } from 'zod';
import { confirmedOperation, transferReviewProblem } from './errors';
import {
  confirmedProvider,
  providerReceipt,
  unconfirmedProvider,
  type ProviderTarget,
} from './provider-receipt';
import { controlHeaders, connectionUnavailableSchema } from './control';
import type {
  AdapterMetadata,
  BalanceHistoryResponse,
  Provider,
  ProviderDetail,
  ProviderRequest,
} from '@/lib/types';
import {
  adapterMetadataSchema,
  adaptersResponseSchema,
  balanceHistoryResponseSchema,
  providerDetailSchema,
  providersResponseSchema,
} from './schemas';
import { requestJson } from './http';

export async function fetchProviders(): Promise<Provider[]> {
  const data = await requestJson({
    path: '/providers',
    expectedStatus: 200,
    controlDocument: true,
    schema: providersResponseSchema,
  });
  return data.providers;
}

export async function fetchProvider(name: string): Promise<ProviderDetail> {
  return requestJson({
    path: '/providers/' + encodeURIComponent(name),
    expectedStatus: 200,
    controlDocument: true,
    schema: providerDetailSchema.refine((row) => row.name === name),
  });
}

export function createProvider(
  settings: ProviderRequest,
  beforeSend?: () => void,
): Promise<ProviderDetail> {
  const review = { settings };
  return confirmedProvider(review, () =>
    requestJson({
      beforeSend,
      path: '/providers',
      method: 'POST',
      body: settings,
      expectedStatus: 202,
      controlDocument: true,
      schema: providerReceipt(review),
    }),
  );
}

export function updateProvider(
  target: ProviderTarget,
  settings: ProviderRequest,
  revision: string,
  transferReview?: string,
  beforeSend?: () => void,
): Promise<ProviderDetail> {
  const headers = controlHeaders(revision, transferReview);
  if (target.provider.name !== settings.name) throw Error('The provider name cannot change.');
  const review = { settings, target };
  return confirmedProvider(review, () =>
    requestJson({
      beforeSend,
      headers,
      path: '/providers/' + encodeURIComponent(settings.name),
      method: 'PUT',
      errorSchemas: { 503: connectionUnavailableSchema },
      body: settings,
      expectedStatus: 200,
      controlDocument: true,
      schema: providerReceipt(review),
    }),
  );
}

export async function deleteProvider(
  name: string,
  revision: string,
  transferReview?: string,
  beforeSend?: () => void,
): Promise<void> {
  const headers = controlHeaders(revision, transferReview);
  await confirmedOperation(
    unconfirmedProvider,
    () =>
      requestJson({
        beforeSend,
        headers,
        path: '/providers/' + encodeURIComponent(name),
        method: 'DELETE',
        errorSchemas: { 503: connectionUnavailableSchema },
        expectedStatus: 200,
        controlDocument: true,
        schema: z.strictObject({ status: z.literal('removed'), name: z.literal(name) }),
      }),
    (error) => !!transferReviewProblem(error),
  );
}

function providerAction(
  action: 'start' | 'stop',
  target: ProviderTarget,
  revision: string,
  beforeSend?: () => void,
): Promise<ProviderDetail> {
  const headers = controlHeaders(revision);
  const review = { action, target };
  return confirmedProvider(review, () =>
    requestJson({
      beforeSend,
      headers,
      path: '/providers/' + encodeURIComponent(target.provider.name) + '/' + action,
      method: 'POST',
      expectedStatus: action === 'start' ? 202 : 200,
      controlDocument: true,
      schema: providerReceipt(review),
    }),
  );
}

export function startProvider(target: ProviderTarget, revision: string, beforeSend?: () => void) {
  return providerAction('start', target, revision, beforeSend);
}
export function stopProvider(target: ProviderTarget, revision: string, beforeSend?: () => void) {
  return providerAction('stop', target, revision, beforeSend);
}

export async function fetchAdapters(): Promise<AdapterMetadata[]> {
  const data = await requestJson({
    path: '/adapters',
    schema: adaptersResponseSchema,
  });
  return data.adapters;
}

export async function fetchAdapter(identifier: string): Promise<AdapterMetadata> {
  return requestJson({
    path: `/adapters/${encodeURIComponent(identifier)}`,
    schema: adapterMetadataSchema,
  });
}

export interface BalanceHistoryFilters {
  limit?: number;
  asset?: string;
}

export async function fetchProviderBalances(
  name: string,
  filters?: BalanceHistoryFilters,
): Promise<BalanceHistoryResponse> {
  const searchParams = filters
    ? {
        ...(filters.limit !== undefined ? { limit: filters.limit } : {}),
        ...(filters.asset ? { asset: filters.asset } : {}),
      }
    : undefined;
  return requestJson({
    path: `/providers/${encodeURIComponent(name)}/balances`,
    searchParams,
    schema: balanceHistoryResponseSchema.refine(
      (p) =>
        p.count === p.balances.length &&
        (filters?.limit == null || p.count <= filters.limit) &&
        p.balances.every(
          (row) => row.provider === name && (!filters?.asset || row.asset === filters.asset),
        ),
    ),
  });
}
