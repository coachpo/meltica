import { z } from 'zod';
import type { OrderJournal, ExecutionJournal } from '@/lib/types';
import { requestJson } from './http';
import { orderRecordSchema, executionRecordSchema } from './schemas';

export interface JournalFilters {
  originId?: string;
  orderId?: string;
  provider?: string;
  state?: string[];
  archived?: boolean;
  q?: string;
  limit: number;
  offset: number;
}

const page = z.object({ more: z.boolean(), offset: z.int().nonnegative() });
export function fetchJournal(filters: JournalFilters, signal?: AbortSignal): Promise<OrderJournal> {
  return requestJson({
    path: '/orders',
    authenticatedRead: true,
    signal,
    searchParams: { ...filters },
    schema: page
      .extend({ orders: z.array(orderRecordSchema) })
      .refine(
        (response) =>
          response.offset === filters.offset &&
          response.orders.length <= filters.limit &&
          response.orders.every(
            (row) =>
              (!filters.orderId || row.id === filters.orderId) &&
              (!filters.originId || row.originId === filters.originId) &&
              (!filters.archived || !!row.retiredAt) &&
              (!filters.provider || row.provider === filters.provider) &&
              (!filters.state?.length || filters.state.includes(row.state)),
          ),
      ),
  });
}

export function fetchJournalExecutions(
  orderId: string,
  offset: number,
  limit: number,
  signal?: AbortSignal,
): Promise<ExecutionJournal> {
  return requestJson({
    path: '/orders/' + encodeURIComponent(orderId) + '/executions',
    authenticatedRead: true,
    signal,
    searchParams: { offset, limit },
    schema: page
      .extend({ executions: z.array(executionRecordSchema) })
      .refine(
        (response) =>
          response.offset === offset &&
          response.executions.length <= limit &&
          response.executions.every((e) => e.orderId === orderId),
      ),
  });
}
