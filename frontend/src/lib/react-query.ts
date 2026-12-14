import { ZodError } from 'zod';
import { ApiError } from './api/errors';
import { QueryClient, type QueryClientConfig } from '@tanstack/react-query';

const defaultConfig: QueryClientConfig = {
  defaultOptions: {
    queries: {
      staleTime: 5_000,
      gcTime: 5 * 60_000,
      refetchOnWindowFocus: true,
      retry: (failureCount, error) => {
        if (
          error instanceof ZodError ||
          (error instanceof ApiError && error.status && error.status < 500)
        )
          return false;
        if (error instanceof Error && /abort|cancel/i.test(error.message)) {
          return false;
        }
        return failureCount < 2;
      },
    },
    mutations: {
      retry: 0,
      // Never replay an operator action automatically after reconnecting.
      networkMode: 'always',
      gcTime: 0,
    },
  },
};

export function createQueryClient(config?: QueryClientConfig) {
  return new QueryClient({
    ...defaultConfig,
    ...config,
    defaultOptions: {
      ...defaultConfig.defaultOptions,
      ...config?.defaultOptions,
      queries: {
        ...defaultConfig.defaultOptions?.queries,
        ...config?.defaultOptions?.queries,
      },
      mutations: {
        ...defaultConfig.defaultOptions?.mutations,
        ...config?.defaultOptions?.mutations,
      },
    },
  });
}
