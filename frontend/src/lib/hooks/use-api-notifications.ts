'use client';
import { useCallback } from 'react';
import { useToast, type ToastOptions } from '@/components/ui/toast-provider';
import type { Message } from '@/lib/locale';
import { errorText } from '@/lib/display';
import { UnsentOperation } from '@/lib/api/errors';

type SuccessOptions = Partial<Omit<ToastOptions, 'variant'>>;
interface ErrorOptions extends Omit<SuccessOptions, 'description'> {
  error?: unknown;
  description?: string;
  fallbackMessage?: Message;
}

export function useApiNotifications() {
  const { show } = useToast();

  const notifySuccess = useCallback(
    (options: SuccessOptions = {}) => {
      show({
        variant: 'success',
        title: options.title ?? 'Request completed',
        description: options.description,
        duration: options.duration ?? 4000,
      });
    },
    [show],
  );

  const notifyError = useCallback(
    (options: ErrorOptions = {}) => {
      if (options.error instanceof UnsentOperation) return;
      const detail =
        options.description ??
        (options.error ? errorText(options.error) : undefined) ??
        options.fallbackMessage ??
        'Something went wrong. Please try again.';

      show({
        variant: 'destructive',
        title: options.title ?? 'Request failed',
        description: ({ problem }) => problem(detail),
        duration: options.duration ?? 5000,
      });
    },
    [show],
  );

  return { notifySuccess, notifyError };
}
