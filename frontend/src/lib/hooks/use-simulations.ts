'use client';
import type { FromReview } from '@/lib/api/control';
import { dispatchPaper } from './use-paper-orders';
import { trackTask } from './use-task-receipts';
import { MissingOperationReceipt } from '@/lib/api/errors';
import type { SimulationSearch } from '@/lib/types';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  listSimulations,
  getSimulation,
  launchSimulation,
  type Launch,
  type PaperAction,
} from '@/lib/api/simulations';
import { queryKeys } from './query-keys';
import { useApiNotifications } from './use-api-notifications';

export function useSimulationIndexQuery(search: SimulationSearch) {
  return useQuery({
    queryKey: queryKeys.simulationPage(search),
    queryFn: async ({ signal }) => ({ ...(await listSimulations(search, signal)), search }),
    gcTime: 0,
    // Preserve the focused sort header and its rows only during a re-sort.
    // Page navigation needs the requested offset so it can be reversed.
    placeholderData: (page) => {
      if (!page) return;
      const previous = page.search;
      const sorting = previous.sort !== search.sort || previous.direction !== search.direction;
      if (
        sorting &&
        !search.offset &&
        previous.q === search.q &&
        previous.mode === search.mode &&
        previous.state === search.state &&
        previous.limit === search.limit
      )
        return page;
    },
    refetchInterval: (query) => (query.state.data?.active ? 2000 : 10000),
  });
}
export function useSimulationQuery(id: string, enabled = true) {
  return useQuery({
    queryKey: queryKeys.simulation(id),
    queryFn: ({ signal }) => getSimulation(id, signal),
    enabled: !!id && enabled,
    gcTime: 30000,
    staleTime: (q) => (q.state.data?.header.finished ? Infinity : 0),
    refetchInterval: (query) => {
      const h = query.state.data?.header;
      if (!h || h.finished) return false;
      return h.observations > 10000 ? 10000 : 2500;
    },
  });
}
export function useLaunchSimulation() {
  const client = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();
  return useMutation({
    mutationFn: (command: Launch & FromReview) =>
      trackTask((remember) => launchSimulation(command, remember, command.beforeSend)),
    onSuccess: (j) =>
      notifySuccess({
        title:
          j.state !== 'queued'
            ? 'Task receipt recovered'
            : j.kind === 'paper'
              ? 'Paper session queued'
              : 'Backtest queued',
        description: j.window.key,
      }),
    onError: (error) => {
      if (!(error instanceof MissingOperationReceipt))
        notifyError({ title: 'Simulation did not start', error });
    },
    onSettled: () =>
      Promise.all([
        client.invalidateQueries({ queryKey: queryKeys.simulationIndex() }),
        client.invalidateQueries({ queryKey: queryKeys.jobs() }),
      ]),
  });
}
export function usePaperAction() {
  const client = useQueryClient();
  const { notifySuccess, notifyError } = useApiNotifications();
  return useMutation({
    mutationFn: (input: PaperAction & FromReview) => dispatchPaper(client, input),
    onSuccess: (queued, input) =>
      notifySuccess({
        title: 'cancel' in input ? 'Cancellation queued' : 'Paper order queued',
        description: queued.id,
      }),
    onError: (error) => {
      if (!(error instanceof MissingOperationReceipt))
        notifyError({ title: 'Paper action failed', error });
    },
    onSettled: (_, __, input) =>
      Promise.all([
        client.invalidateQueries({ queryKey: queryKeys.simulation(input.id) }),
        client.invalidateQueries({ queryKey: queryKeys.simulationIndex() }),
      ]),
  });
}
