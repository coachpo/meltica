import { z } from 'zod';
import { confirmedOperation } from './errors';
import { canonicalHash } from '@/lib/strategy-selector';
import { redactSettings, sameSettings } from '@/lib/settings';
import {
  changedScope,
  changesOrigin,
  normalizedSelector,
  retainRevision,
  reviewedStrategyName,
  selection,
} from '@/lib/instance-definition';
import { controlHeaders } from './control';
import type {
  ExecutionHistoryResponse,
  InstanceActionResponse,
  InstanceSnapshotResponse,
  InstanceSpec,
  InstanceSummary,
  OrderHistoryResponse,
} from '@/lib/types';
import {
  executionHistoryResponseSchema,
  instanceActionResponseSchema,
  instanceSnapshotResponseSchema,
  instancesResponseSchema,
  orderHistoryResponseSchema,
} from './schemas';
import { requestJson } from './http';

export interface InstanceListFilters {
  running?: boolean;
}

export interface OrderHistoryFilters {
  originId: string;
  limit?: number;
  provider?: string;
  state?: string[];
}

export interface ExecutionHistoryFilters {
  originId: string;
  limit?: number;
  provider?: string;
  orderId?: string;
}

export async function fetchInstances(): Promise<InstanceSummary[]> {
  const data = await requestJson({
    path: '/strategy/instances',
    expectedStatus: 200,
    controlDocument: true,
    schema: instancesResponseSchema,
  });
  return data.instances;
}

export async function fetchInstance(id: string): Promise<InstanceSnapshotResponse> {
  return requestJson({
    path: `/strategy/instances/${encodeURIComponent(id)}`,
    expectedStatus: 200,
    controlDocument: true,
    schema: instanceSnapshotResponseSchema.refine((item) => item.id === id),
  });
}

const unconfirmed =
  'The instance change was not confirmed. Check the original ID, revision and running state before a new review.';

function definitionReceipt(spec: InstanceSpec, before?: InstanceSnapshotResponse) {
  const wanted = retainRevision(spec, before).strategy;
  const config = redactSettings({ dry_run: true, ...wanted.config });
  return instanceSnapshotResponseSchema.refine((row) => {
    const selected = row.strategy;
    if (
      row.id !== spec.id ||
      row.pendingStop ||
      row.baseline !== (before?.baseline ?? false) ||
      selected.identifier !== reviewedStrategyName(wanted) ||
      selected.selector !== normalizedSelector(selection(wanted)) ||
      (wanted.contract !== undefined && wanted.contract !== selected.contract) ||
      (wanted.hash && canonicalHash(wanted.hash) !== selected.hash) ||
      changedScope(spec, row) ||
      !sameSettings(config, selected.config)
    )
      return false;
    // A settings-only change retains its owner. A new execution scope
    // starts stopped, with none of the previous definition's orders.
    if (!before || changesOrigin(before, row))
      return !row.running && row.openOrders === 0 && row.originId !== before?.originId;
    return row.originId === before.originId && row.running === before.running;
  });
}

export function createInstance(
  spec: InstanceSpec,
  revision: string,
  beforeSend?: () => void,
): Promise<InstanceSnapshotResponse> {
  const headers = controlHeaders(revision);
  return confirmedOperation(unconfirmed, () =>
    requestJson({
      beforeSend,
      path: '/strategy/instances',
      method: 'POST',
      headers,
      body: spec,
      expectedStatus: 201,
      controlDocument: true,
      schema: definitionReceipt(spec),
    }),
  );
}

export function updateInstance(
  before: InstanceSnapshotResponse,
  spec: InstanceSpec,
  revision: string,
  beforeSend?: () => void,
): Promise<InstanceSnapshotResponse> {
  const headers = controlHeaders(revision);
  if (before.id !== spec.id) throw new Error('The instance ID cannot change.');
  return confirmedOperation(unconfirmed, () =>
    requestJson({
      beforeSend,
      path: '/strategy/instances/' + encodeURIComponent(before.id),
      method: 'PUT',
      headers,
      body: spec,
      expectedStatus: 200,
      controlDocument: true,
      schema: definitionReceipt(spec, before),
    }),
  );
}

export async function deleteInstance(
  id: string,
  revision: string,
  beforeSend?: () => void,
): Promise<void> {
  const headers = controlHeaders(revision);
  await confirmedOperation(unconfirmed, () =>
    requestJson({
      beforeSend,
      headers,
      path: `/strategy/instances/${encodeURIComponent(id)}`,
      method: 'DELETE',
      expectedStatus: 200,
      controlDocument: true,
      schema: z.strictObject({ status: z.literal('removed'), id: z.literal(id) }),
    }),
  );
}

function instanceAction(
  action: InstanceActionResponse['action'],
  id: string,
  revision: string,
  beforeSend?: () => void,
): Promise<InstanceActionResponse> {
  const headers = controlHeaders(revision);
  return confirmedOperation(unconfirmed, () =>
    requestJson({
      beforeSend,
      headers,
      path: `/strategy/instances/${encodeURIComponent(id)}/${action}`,
      method: 'POST',
      expectedStatus: 200,
      controlDocument: true,
      schema: instanceActionResponseSchema.refine(
        (item) => item.id === id && item.action === action,
      ),
    }),
  );
}
export function startInstance(id: string, revision: string, beforeSend?: () => void) {
  return instanceAction('start', id, revision, beforeSend);
}
export function stopInstance(id: string, revision: string, beforeSend?: () => void) {
  return instanceAction('stop', id, revision, beforeSend);
}

export async function fetchInstanceOrders(
  id: string,
  filters: OrderHistoryFilters,
): Promise<OrderHistoryResponse> {
  const searchParams = {
    ...(filters.limit !== undefined ? { limit: filters.limit } : {}),
    ...(filters.provider ? { provider: filters.provider } : {}),
    ...(filters.state?.length ? { state: filters.state } : {}),
  };
  return requestJson({
    path: `/strategy/instances/${encodeURIComponent(id)}/orders`,
    searchParams,
    schema: orderHistoryResponseSchema.refine(
      (p) =>
        p.count === p.orders.length &&
        (filters.limit == null || p.count <= filters.limit) &&
        p.orders.every(
          (row) =>
            row.originId === filters.originId &&
            row.strategyInstance === id &&
            !row.retiredAt &&
            (!filters.provider || row.provider === filters.provider) &&
            (!filters.state?.length || filters.state.includes(row.state)),
        ),
    ),
  });
}

export async function fetchInstanceExecutions(
  id: string,
  filters: ExecutionHistoryFilters,
): Promise<ExecutionHistoryResponse> {
  const searchParams = {
    ...(filters.limit !== undefined ? { limit: filters.limit } : {}),
    ...(filters.provider ? { provider: filters.provider } : {}),
    ...(filters.orderId ? { orderId: filters.orderId } : {}),
  };
  return requestJson({
    path: `/strategy/instances/${encodeURIComponent(id)}/executions`,
    searchParams,
    schema: executionHistoryResponseSchema.refine(
      (p) =>
        p.count === p.executions.length &&
        (filters.limit == null || p.count <= filters.limit) &&
        p.executions.every(
          (row) =>
            row.originId === filters.originId &&
            row.strategyInstance === id &&
            (!filters.provider || row.provider === filters.provider) &&
            (!filters.orderId || row.orderId === filters.orderId),
        ),
    ),
  });
}
